# MCP Proxy with SSO

A lightweight HTTP proxy that authenticates users via OAuth device code flow and routes MCP (Model Context Protocol) requests through your AI gateway with user SSO tokens.

## Overview

This proxy solves the MCP authentication problem by:
1. **Centralizing authentication**: Users authenticate once with the proxy via OAuth
2. **Automatic token management**: Handles token refresh and storage transparently
3. **JWT injection**: Injects user identity into MCP requests sent to your gateway
4. **Host-based routing**: Only allows traffic to configured MCP hostnames

## Features

### Phase 1: Basic HTTP Proxy ✅
- HTTP/HTTPS proxy server
- Hostname-based routing to MCP hosts
- Configuration via JSON file
- Health check endpoint
- Request logging and error handling

### Phase 2: OAuth Authentication ✅
- OAuth 2.0 device code flow
- Automatic token refresh
- Secure token storage (`~/.mcp-proxy/tokens.json`)
- Support for any OIDC-compliant identity provider

### Phase 3: JWT Injection & Gateway Integration ✅
- JWT ID token injection into all MCP requests
- Authorization header: `Bearer <id_token>`
- Original host preservation: `X-Original-Host`
- Enhanced request logging with JWT information
- Both HTTP and HTTPS CONNECT support
- Health check shows JWT status and availability

### Phase 4: Production Ready (Coming Soon)
- Cross-platform builds
- Service installation
- VS Code integration docs

## Quick Start

### 1. Build the Proxy

```bash
go build -o mcp-proxy .
```

### 2. Configure OAuth

Edit `proxy-config.json` with your OAuth settings:

```json
{
  "proxy_port": 9090,
  "mcp_hosts": [
    "mcp.github.com",
    "api.anthropic.com",
    "mcp.openai.com"
  ],
  "gateway_url": "https://agentgateway.dev",
  "oauth": {
    "client_id": "your-client-id",
    "client_secret": "your-client-secret",
    "issuer_url": "https://your-identity-provider.com",
    "scopes": "openid profile email"
  }
}
```

### 3. Run the Proxy

```bash
# Start with existing tokens (if available)
./mcp-proxy

# Start fresh (remove existing tokens and re-authenticate)
./mcp-proxy --clean
```

On first run, you'll see:
```
=== OAuth Authentication Required ===
Please visit: https://your-identity-provider.com/device
Enter code: ABC123
Code expires in: 600 seconds
Waiting for authentication...
```

### 4. Test the Proxy

```bash
# Test health check
curl http://localhost:9090/health

# Test MCP routing
curl -x http://localhost:9090 http://mcp.github.com/test
```

## Configuration

### OAuth Settings

| Field | Description | Required |
|-------|-------------|----------|
| `client_id` | OAuth client identifier | Yes |
| `client_secret` | OAuth client secret | Yes |
| `issuer_url` | OIDC issuer URL | Yes |
| `scopes` | OAuth scopes (default: "openid profile email") | No |

### MCP Hosts

Only requests to configured MCP hostnames are allowed:
- `mcp.github.com`
- `api.anthropic.com` 
- `mcp.openai.com`
- Custom hosts as needed

### Gateway URL

All MCP requests are forwarded to your AI gateway (`agentgateway.dev`).

## Architecture

```
VS Code/Cursor → MCP Proxy → agentgateway.dev → MCP Servers
                (OAuth)     (JWT + Host)
```

1. **VS Code** connects to proxy (no auth needed)
2. **Proxy** authenticates user via OAuth device code flow
3. **Proxy** forwards MCP requests to gateway with:
   - `Authorization: Bearer <id_token>` - User's JWT identity
   - `X-Original-Host: <mcp-host>` - Original MCP server hostname
   - Enhanced logging of user context
4. **agentgateway.dev** receives requests with full user identity and routing context
5. **Gateway** makes authenticated calls to actual MCP servers using the user's JWT

## Token Management

- **Storage**: `~/.mcp-proxy/tokens.json` (encrypted, 600 permissions)
- **Refresh**: Automatic token refresh when expiring within 5 minutes
- **Persistence**: Tokens survive proxy restarts
- **Security**: File permissions restrict access to owner only

## Testing

Run the test script to verify functionality:

```bash
./test-proxy.sh
```

This tests:
- Health check endpoint
- MCP host routing
- Non-MCP host blocking
- HTTPS support
- Authentication status

## Development

### Dependencies

```bash
go mod tidy
```

### Build

```bash
go build -o mcp-proxy .
```

### Run

```bash
# Normal mode - uses existing tokens if available
./mcp-proxy

# Clean mode - removes existing tokens and forces re-authentication
./mcp-proxy --clean
```

### Clean Mode

The `--clean` flag is useful for:
- **Development testing** - fresh authentication each time
- **Debugging auth issues** - clear out corrupted tokens  
- **Security** - force re-authentication when needed
- **Testing different users** - clear previous user's tokens
- **Token rotation** - ensure fresh tokens are used

## Troubleshooting

### Authentication Issues

1. **Check OAuth config**: Verify `client_id`, `client_secret`, and `issuer_url`
2. **Token storage**: Check `~/.mcp-proxy/tokens.json` permissions
3. **Network**: Ensure proxy can reach your identity provider

### Routing Issues

1. **Host configuration**: Verify MCP hosts in `proxy-config.json`
2. **Gateway connectivity**: Test connection to `agentgateway.dev`
3. **Port conflicts**: Check if port 9090 is available

### Common Errors

- `Authentication failed`: Check OAuth credentials and network
- `Host not allowed`: Add hostname to `mcp_hosts` list
- `Gateway unavailable`: Verify gateway URL and connectivity

## Next Steps

- [ ] Phase 3: JWT injection and header modification
- [ ] Phase 4: Cross-platform builds and service installation
- [ ] VS Code/Cursor integration documentation
- [ ] Advanced configuration options
- [ ] Metrics and monitoring

## License

MIT License - see LICENSE file for details.
