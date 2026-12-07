package idemcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	// StdioBridgeFlag invokes the Huncrow binary as a lightweight MCP stdio-to-HTTP bridge.
	StdioBridgeFlag = "--huncrow-mcp-stdio"
	// EnvBridgeURL carries the loopback Streamable HTTP MCP URL for the stdio bridge.
	EnvBridgeURL = "HUNCROW_MCP_URL"
	// EnvBridgeToken carries the 256-bit bearer token for the stdio bridge.
	EnvBridgeToken = "HUNCROW_MCP_TOKEN"

	bridgeMaxLineBytes    = 1 << 20
	bridgeRequestTimeout  = 15 * time.Second
	bridgeMaxResponseSize = 4 << 20
)

// RunStdioBridge handles self-exec MCP stdio bridge invocations.
// When args do not start with StdioBridgeFlag it returns (0, false) immediately
// with zero I/O so normal application startup pays negligible overhead.
func RunStdioBridge(args []string, getenv func(string) string, stdin io.Reader, stdout io.Writer) (int, bool) {
	if len(args) == 0 || args[0] != StdioBridgeFlag {
		return 0, false
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	if stdin == nil {
		stdin = os.Stdin
	}
	if stdout == nil {
		stdout = os.Stdout
	}
	endpoint := strings.TrimSpace(getenv(EnvBridgeURL))
	token := strings.TrimSpace(getenv(EnvBridgeToken))
	if !isAllowedBridgeURL(endpoint) || token == "" {
		return 1, true
	}
	if err := runStdioBridgeLoop(context.Background(), endpoint, token, stdin, stdout); err != nil {
		return 1, true
	}
	return 0, true
}

func isAllowedBridgeURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Host == "" {
		return false
	}
	return isLoopbackHost(u.Host) && strings.HasPrefix(u.Path, "/mcp/")
}

func runStdioBridgeLoop(ctx context.Context, endpoint, token string, stdin io.Reader, stdout io.Writer) error {
	// Never route loopback MCP bridge traffic through HTTP_PROXY/ALL_PROXY.
	client := &http.Client{
		Transport: &http.Transport{Proxy: nil},
		Timeout:   bridgeRequestTimeout,
	}
	defer client.CloseIdleConnections()

	br := bufio.NewReaderSize(stdin, 16*1024)
	var mcpSessionID string

	for {
		line, err := readLineBounded(br, bridgeMaxLineBytes)
		if errors.Is(err, io.EOF) {
			if len(bytes.TrimSpace(line)) == 0 {
				return nil
			}
			// Process final line without trailing newline, then exit.
			if fwdErr := forwardBridgeLine(ctx, client, endpoint, token, &mcpSessionID, line, stdout); fwdErr != nil {
				return fwdErr
			}
			return nil
		}
		if err != nil {
			return err
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		if err := forwardBridgeLine(ctx, client, endpoint, token, &mcpSessionID, trimmed, stdout); err != nil {
			return err
		}
	}
}

func forwardBridgeLine(
	ctx context.Context,
	client *http.Client,
	endpoint, token string,
	mcpSessionID *string,
	line []byte,
	stdout io.Writer,
) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(line))
	if err != nil {
		return writeBridgeFallbackError(stdout, line, fmt.Sprintf("build request: %v", err))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if *mcpSessionID != "" {
		req.Header.Set("Mcp-Session-Id", *mcpSessionID)
	}

	resp, err := client.Do(req)
	if err != nil {
		return writeBridgeFallbackError(stdout, line, fmt.Sprintf("ide mcp bridge unreachable: %v", err))
	}
	defer resp.Body.Close()

	if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
		*mcpSessionID = sid
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, bridgeMaxResponseSize+1))
	if readErr != nil {
		return writeBridgeFallbackError(stdout, line, fmt.Sprintf("read ide mcp response: %v", readErr))
	}
	if len(body) > bridgeMaxResponseSize {
		return writeBridgeFallbackError(stdout, line, "ide mcp response exceeded size limit")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = resp.Status
		}
		return writeBridgeFallbackError(stdout, line, fmt.Sprintf("ide mcp HTTP %d: %s", resp.StatusCode, msg))
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil
	}
	// Compact to a single JSON line so stdio framing stays strictly NDJSON.
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err == nil {
		trimmed = compact.Bytes()
	}
	if _, err := stdout.Write(append(trimmed, '\n')); err != nil {
		return err
	}
	return nil
}

func writeBridgeFallbackError(stdout io.Writer, rawReq []byte, message string) error {
	var header struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(rawReq, &header); err != nil || len(bytes.TrimSpace(header.ID)) == 0 {
		return nil
	}
	data, err := json.Marshal(rpcResponse{
		JSONRPC: "2.0",
		ID:      header.ID,
		Error:   &rpcError{Code: -32000, Message: message},
	})
	if err != nil {
		return err
	}
	_, err = stdout.Write(append(data, '\n'))
	return err
}

func readLineBounded(br *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > limit {
			return nil, errors.New("idemcp: stdio line exceeds limit")
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return buf, err
		}
	}
}
