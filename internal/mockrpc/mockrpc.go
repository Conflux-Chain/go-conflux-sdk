// Package mockrpc provides an in-process JSON-RPC node for unit tests.
package mockrpc

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// Handler returns the result or error of a JSON-RPC request.
type Handler func(params []json.RawMessage) (result interface{}, err error)

// Node is a JSON-RPC node which only supports the registered methods.
type Node struct {
	URL string

	mu       sync.Mutex
	handlers map[string]Handler
}

// New starts a node which will be closed when the test completes. It responds the basic chain infos by default.
func New(t *testing.T, chainID, networkID uint32) *Node {
	node := &Node{handlers: make(map[string]Handler)}
	node.Return("cfx_getStatus", map[string]interface{}{
		"bestHash":         "0x1111111111111111111111111111111111111111111111111111111111111111",
		"chainId":          fmt.Sprintf("0x%x", chainID),
		"networkId":        fmt.Sprintf("0x%x", networkID),
		"epochNumber":      "0x64",
		"blockNumber":      "0x64",
		"pendingTxNumber":  "0x0",
		"latestCheckpoint": "0x0",
		"latestConfirmed":  "0x0",
		"latestFinalized":  "0x0",
		"latestState":      "0x0",
	})
	node.Return("cfx_epochNumber", "0x64")
	node.Return("cfx_gasPrice", "0x3b9aca00")

	server := httptest.NewServer(http.HandlerFunc(node.serve))
	t.Cleanup(server.Close)
	node.URL = server.URL
	return node
}

// Handle registers the handler of the method.
func (n *Node) Handle(method string, handler Handler) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.handlers[method] = handler
}

// Return makes the method always respond the result.
func (n *Node) Return(method string, result interface{}) {
	n.Handle(method, func([]json.RawMessage) (interface{}, error) { return result, nil })
}

func (n *Node) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	var batch []json.RawMessage
	if json.Unmarshal(body, &batch) != nil {
		json.NewEncoder(w).Encode(n.respond(body))
		return
	}

	responses := make([]interface{}, 0, len(batch))
	for _, request := range batch {
		responses = append(responses, n.respond(request))
	}
	json.NewEncoder(w).Encode(responses)
}

func (n *Node) respond(data []byte) interface{} {
	var request struct {
		ID     json.RawMessage   `json:"id"`
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	json.Unmarshal(data, &request)

	n.mu.Lock()
	handler := n.handlers[request.Method]
	n.mu.Unlock()

	response := map[string]interface{}{"jsonrpc": "2.0", "id": request.ID}
	if handler == nil {
		response["error"] = map[string]interface{}{"code": -32601, "message": "method not found: " + request.Method}
	} else if result, err := handler(request.Params); err != nil {
		response["error"] = map[string]interface{}{"code": -32000, "message": err.Error()}
	} else {
		response["result"] = result
	}
	return response
}
