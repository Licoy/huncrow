package acp

import (
	"encoding/json"
	"fmt"
	"slices"
)

// EnvVariable describes an environment variable entry in an ACP stdio MCP server config.
type EnvVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// HTTPHeader describes an HTTP header entry in an ACP HTTP/SSE MCP server config.
type HTTPHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type stdioMCPServerWire struct {
	Name    string        `json:"name"`
	Command string        `json:"command"`
	Args    []string      `json:"args"`
	Env     []EnvVariable `json:"env"`
}

type httpMCPServerWire struct {
	Type    string       `json:"type"`
	Name    string       `json:"name"`
	URL     string       `json:"url"`
	Headers []HTTPHeader `json:"headers"`
}

// StdioMCPServer encodes an ACP v1 stdio MCP server configuration.
// ACP v1 stdio entries intentionally omit a "type" field and require non-null
// args and env arrays.
func StdioMCPServer(name, command string, args []string, env []EnvVariable) (json.RawMessage, error) {
	if name == "" {
		return nil, fmt.Errorf("acp: stdio MCP server name is required")
	}
	if command == "" {
		return nil, fmt.Errorf("acp: stdio MCP server command is required")
	}
	if args == nil {
		args = []string{}
	} else {
		args = slices.Clone(args)
	}
	if env == nil {
		env = []EnvVariable{}
	} else {
		env = slices.Clone(env)
	}
	data, err := json.Marshal(stdioMCPServerWire{
		Name:    name,
		Command: command,
		Args:    args,
		Env:     env,
	})
	if err != nil {
		return nil, err
	}
	return json.RawMessage(data), nil
}

// HTTPMCPServer encodes an ACP v1 HTTP MCP server configuration.
// Callers should only send HTTP servers when the agent advertised mcpCapabilities.http.
func HTTPMCPServer(name, url string, headers []HTTPHeader) (json.RawMessage, error) {
	if name == "" {
		return nil, fmt.Errorf("acp: HTTP MCP server name is required")
	}
	if url == "" {
		return nil, fmt.Errorf("acp: HTTP MCP server url is required")
	}
	if headers == nil {
		headers = []HTTPHeader{}
	} else {
		headers = slices.Clone(headers)
	}
	data, err := json.Marshal(httpMCPServerWire{
		Type:    "http",
		Name:    name,
		URL:     url,
		Headers: headers,
	})
	if err != nil {
		return nil, err
	}
	return json.RawMessage(data), nil
}
