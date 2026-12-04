// Package remoteproto implements the multiplexed binary framing layer,
// bidirectional JSON-RPC control protocol, and typed DTO schema shared by
// Huncrow's desktop client and the remote huncrow-remote agent.
//
// All exported connection types (Mux, Stream, RPCConn) are safe for concurrent
// use from multiple goroutines.
package remoteproto
