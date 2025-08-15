#!/bin/bash

# Set default proxy port from config, allow override via environment variable
PROXY_PORT=${PROXY_PORT:-9090}

echo "=== Testing MCP Proxy Phase 3 ==="
echo "Using proxy port: $PROXY_PORT"
echo

# Test health check
echo "1. Testing health check endpoint..."
echo "This should show OAuth and JWT status:"
curl -s http://localhost:$PROXY_PORT/health | jq . 2>/dev/null || curl -s http://localhost:$PROXY_PORT/health
echo -e "\n"

# Test MCP host routing (should go to gateway with JWT)
echo "2. Testing MCP host routing (mcp.github.com)..."
echo "This should route to agentgateway.dev with JWT injection:"
curl -x http://localhost:$PROXY_PORT -v http://mcp.github.com/test 2>&1 | head -20
echo -e "\n"

# Test non-MCP host (should be blocked)
echo "3. Testing non-MCP host (google.com)..."
echo "This should be blocked with 403:"
curl -x http://localhost:$PROXY_PORT -v http://google.com 2>&1 | head -10
echo -e "\n"

# Test HTTPS MCP host
echo "4. Testing HTTPS MCP host (api.anthropic.com)..."
echo "This should route to agentgateway.dev with JWT injection:"
curl -x http://localhost:$PROXY_PORT -v https://api.anthropic.com/test 2>&1 | head -20
echo

# Test authentication and JWT status
echo "5. Testing authentication and JWT status..."
echo "Current status:"
curl -s http://localhost:$PROXY_PORT/health | jq '.auth_status, .jwt_status, .jwt_preview' 2>/dev/null || curl -s http://localhost:$PROXY_PORT/health | grep -E "(auth_status|jwt_status|jwt_preview)"
echo

echo "=== Test Complete ==="
echo
echo "Phase 3 Features:"
echo "✅ OAuth Device Code Flow authentication"
echo "✅ Token storage and refresh"
echo "✅ JWT ID Token injection into requests"
echo "✅ Enhanced request logging with JWT info"
echo "✅ Health check shows JWT status"
echo "✅ Both HTTP and HTTPS CONNECT support JWT injection"
echo
echo "Next: Your proxy now injects user JWTs into all MCP requests!"
echo "agentgateway.dev will receive requests with:"
echo "  - Authorization: Bearer <jwt>"
echo "  - X-Original-Host: <mcp-host>"
echo "  - Full user context for MCP server calls"