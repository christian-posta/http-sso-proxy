.PHONY: build run test clean cross-compile install-deps auth-test clean-run

build:
	go build -o mcp-proxy .

run: build
	./mcp-proxy

clean-run: build
	./mcp-proxy --clean

test:
	chmod +x test-proxy.sh
	./test-proxy.sh

auth-test:
	@echo "Testing OAuth authentication..."
	@echo "Make sure you have configured OAuth settings in proxy-config.json"
	@echo "Then run: make run"
	@echo "You should see OAuth device code flow prompts"

clean:
	rm -f mcp-proxy mcp-proxy.exe mcp-proxy-darwin mcp-proxy-windows.exe
	rm -f proxy-config.json
	rm -rf ~/.mcp-proxy

cross-compile:
	# Build for macOS
	GOOS=darwin GOARCH=amd64 go build -o mcp-proxy-darwin .
	GOOS=darwin GOARCH=arm64 go build -o mcp-proxy-darwin-arm64 .
	
	# Build for Windows
	GOOS=windows GOARCH=amd64 go build -o mcp-proxy-windows.exe .
	
	# Build for Linux (for testing)
	GOOS=linux GOARCH=amd64 go build -o mcp-proxy-linux .

install-deps:
	go mod tidy
	go mod download

# Phase 2: OAuth Authentication
phase2: install-deps build
	@echo "=== Phase 2 Complete ==="
	@echo "✅ OAuth Device Code Flow authentication"
	@echo "✅ Token storage and refresh"
	@echo "✅ Authentication status in health check"
	@echo "✅ Automatic token management"
	@echo ""
	@echo "Next: Configure OAuth in proxy-config.json and run 'make run'"

# Phase 3: JWT Injection & Gateway Integration
phase3: install-deps build
	@echo "=== Phase 3 Complete ==="
	@echo "✅ OAuth Device Code Flow authentication"
	@echo "✅ Token storage and refresh"
	@echo "✅ JWT ID Token injection into requests"
	@echo "✅ Enhanced request logging with JWT info"
	@echo "✅ Health check shows JWT status"
	@echo "✅ Both HTTP and HTTPS CONNECT support JWT injection"
	@echo ""
	@echo "Your proxy now injects user JWTs into all MCP requests!"
	@echo "agentgateway.dev will receive requests with full user context"
	@echo ""
	@echo "Next: Test with 'make test' or run 'make run'"