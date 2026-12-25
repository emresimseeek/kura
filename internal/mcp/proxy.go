package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// bearer adds the API key to every request. The transport follows redirects
// only within one origin, so the key does not reach another server.
type bearer string

func (key bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(key))
	return http.DefaultTransport.RoundTrip(r)
}

// Proxy offers the tools of the Kura server at address over stdio. The server
// does all the work, so both ways in behave the same.
func Proxy(ctx context.Context, address, key, version string) error {
	return ProxyWithVersion(ctx, address, key, version, nil)
}

// ProxyWithVersion behaves like Proxy and invokes onKuraVersion once when
// the remote MCP server identifies itself as "kura" with a non-empty version.
func ProxyWithVersion(ctx context.Context, address, key, version string, onKuraVersion func(string)) error {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("KURA_URL must be an http or https address")
	}
	if !strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/mcp") {
		u = u.JoinPath("mcp")
	}
	return proxyEndpoint(ctx, u.String(), key, version, false, onKuraVersion)
}

// ProxyExact offers the tools of an arbitrary streamable HTTP MCP endpoint over stdio
// without rewriting its path. key may be empty when no Authorization header is needed.
func ProxyExact(ctx context.Context, endpoint, key, version string) error {
	return ProxyExactWithVersion(ctx, endpoint, key, version, nil)
}

// ProxyExactWithVersion behaves like ProxyExact and invokes onKuraVersion once
// when the remote MCP server identifies itself as "kura" with a non-empty version.
func ProxyExactWithVersion(ctx context.Context, endpoint, key, version string, onKuraVersion func(string)) error {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("KURA_MCP_URL must be an http or https address")
	}
	return proxyEndpoint(ctx, u.String(), key, version, true, onKuraVersion)
}

func proxyEndpoint(ctx context.Context, endpoint, key, version string, noRedirect bool, onKuraVersion func(string)) error {
	httpClient := &http.Client{}
	if key != "" {
		httpClient.Transport = bearer(key)
	}
	if noRedirect {
		httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "kura-stdio", Version: version}, nil)
	session, err := client.Connect(ctx, &sdk.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: httpClient, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		if noRedirect {
			return fmt.Errorf("cannot reach MCP server: %w", err)
		}
		return fmt.Errorf("cannot reach Kura, check KURA_URL and KURA_API_KEY: %w", err)
	}
	defer session.Close()

	if onKuraVersion != nil {
		if hello := session.InitializeResult(); hello != nil && hello.ServerInfo != nil && hello.ServerInfo.Name == "kura" && hello.ServerInfo.Version != "" {
			onKuraVersion(hello.ServerInfo.Version)
		}
	}

	options := &sdk.ServerOptions{Instructions: instructions}
	if hello := session.InitializeResult(); hello != nil && hello.Instructions != "" {
		// They go with the tools of the server, which can be of another version.
		options.Instructions = hello.Instructions
	}
	server := sdk.NewServer(&sdk.Implementation{Name: "kura", Version: version}, options)
	server.AddReceivingMiddleware(oldNames)
	forward := func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		params := &sdk.CallToolParams{Name: req.Params.Name}
		if info := req.ClientInfo(); info != nil {
			// The server should hear who really calls.
			params.Meta = sdk.Meta{sdk.MetaKeyClientInfo: info}
		}
		if len(req.Params.Arguments) > 0 {
			params.Arguments = req.Params.Arguments
		}
		return session.CallTool(ctx, params)
	}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			return err
		}
		server.AddTool(tool, forward)
	}
	if err := server.Run(ctx, &sdk.StdioTransport{}); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}
