.PHONY: build run test clean cross-compile

build:
	go build -o mcp-proxy .

run: build
	./mcp-proxy

test:
	chmod +x test-proxy.sh
	./test-proxy.sh

clean:
	rm -f mcp-proxy mcp-proxy.exe mcp-proxy-darwin mcp-proxy-windows.exe
	rm -f proxy-config.json

cross-compile:
	# Build for macOS
	GOOS=darwin GOARCH=amd64 go build -o mcp-proxy-darwin .
	GOOS=darwin GOARCH=arm64 go build -o mcp-proxy-darwin-arm64 .
	
	# Build for Windows
	GOOS=windows GOARCH=amd64 go build -o mcp-proxy-windows.exe .
	
	# Build for Linux (for testing)
	GOOS=linux GOARCH=amd64 go build -o mcp-proxy-linux .

install-deps:
	# No external dependencies needed for Phase 1, only standard library