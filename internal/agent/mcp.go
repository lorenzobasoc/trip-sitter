// Package agent espone all'agente il server MCP e il hook Stop del tool.
package agent

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"trip-sitter/internal/feedback"
	"trip-sitter/internal/intent"
)

type declareArgs struct {
	IntentID  string   `json:"intent_id" jsonschema:"identificatore dell'intento, es. sconto-15"`
	Title     string   `json:"title" jsonschema:"titolo breve dell'intento"`
	Rationale string   `json:"rationale" jsonschema:"perché la modifica è stata fatta"`
	Symbols   []string `json:"symbols" jsonschema:"simboli toccati: \"path/file.py\" (file intero) oppure \"path/file.py::nome\""`
}

// NewMCPServer espone declare_change e get_review_feedback; stateDir è <progetto>/.trip-sitter.
func NewMCPServer(stateDir string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "trip-sitter", Version: "0.1.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "declare_change",
		Description: "Dichiara l'intento di una modifica: quali simboli cambiano e perché.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in declareArgs) (*mcp.CallToolResult, any, error) {
		err := intent.Declare(stateDir, intent.Intent{ID: in.IntentID, Title: in.Title, Rationale: in.Rationale, Symbols: in.Symbols})
		if err != nil {
			return nil, nil, err
		}
		return textResult("Intento " + in.IntentID + " dichiarato."), nil, nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_review_feedback",
		Description: "Restituisce i commenti aperti della review, con le prove, e li segna come inviati.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		open, err := feedback.Open(stateDir)
		if err != nil {
			return nil, nil, err
		}
		if len(open) == 0 {
			return textResult("Nessun commento aperto."), nil, nil
		}
		ids := make([]string, len(open))
		for i, c := range open {
			ids[i] = c.ID
		}
		if err := feedback.MarkSent(stateDir, ids); err != nil {
			return nil, nil, err
		}
		return textResult(feedback.Format(open)), nil, nil
	})
	return server
}

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}
