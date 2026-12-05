package cagemcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Lee-xeo/Claude-Cage/internal/hubserver"
)

type mailSearchInput struct {
	Account string `json:"account,omitempty" jsonschema:"Gmail account id or email; optional when exactly one account is connected"`
	Query   string `json:"query,omitempty" jsonschema:"Gmail search query, for example from:proton.me or label:inbox"`
	Limit   int    `json:"limit,omitempty" jsonschema:"maximum messages, 1-200, default 30"`
}

type mailReadInput struct {
	Account string `json:"account,omitempty" jsonschema:"Gmail account id or email; optional when exactly one account is connected"`
	ID      string `json:"id" jsonschema:"Gmail message id returned by mail_search"`
}

func (s *Server) registerMailTools(server *mcp.Server) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "mail_accounts",
		Description: "List Gmail accounts connected in Cage. OAuth tokens are never returned.",
		Annotations: readOnly,
	}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		accounts, err := hubserver.MailAccounts(s.Root)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(accounts)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "mail_search",
		Description: "Search the Gmail inbox using Gmail query syntax and return message metadata. Read-only; does not send, delete or modify mail.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mailSearchInput) (*mcp.CallToolResult, any, error) {
		messages, unseen, total, err := hubserver.SearchGmail(ctx, s.Root, in.Account, in.Query, in.Limit)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(map[string]any{"messages": messages, "unseen": unseen, "total": total})
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "mail_read",
		Description: "Read one Gmail message returned by mail_search, including decoded text body and attachment names. Read-only.",
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in mailReadInput) (*mcp.CallToolResult, any, error) {
		detail, err := hubserver.ReadGmail(ctx, s.Root, in.Account, in.ID)
		if err != nil {
			return nil, nil, err
		}
		return jsonResult(detail)
	})
}
