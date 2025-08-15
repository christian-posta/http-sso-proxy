package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"
)

// Config represents the proxy configuration
type Config struct {
	ProxyPort  int         `json:"proxy_port"`
	MCPHosts   []string    `json:"mcp_hosts"`
	GatewayURL string      `json:"gateway_url"`
	LogLevel   string      `json:"log_level"`
	OAuth      *AuthConfig `json:"oauth"`
}

// SimpleProxy handles HTTP requests and routes them appropriately
type SimpleProxy struct {
	config      *Config
	gatewayURL  *url.URL
	logger      *log.Logger
	authManager *AuthManager
}

// NewSimpleProxy creates a new proxy instance
func NewSimpleProxy(config *Config) (*SimpleProxy, error) {
	gatewayURL, err := url.Parse(config.GatewayURL)
	if err != nil {
		return nil, fmt.Errorf("invalid gateway URL: %w", err)
	}

	logger := log.New(os.Stdout, "[PROXY] ", log.LstdFlags|log.Lshortfile)

	// Initialize auth manager if OAuth config is provided
	var authManager *AuthManager
	if config.OAuth != nil {
		authManager, err = NewAuthManager(config.OAuth, logger)
		if err != nil {
			return nil, fmt.Errorf("failed to create auth manager: %w", err)
		}
	}

	return &SimpleProxy{
		config:      config,
		gatewayURL:  gatewayURL,
		logger:      logger,
		authManager: authManager,
	}, nil
}

// ServeHTTP implements the http.Handler interface
func (p *SimpleProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	startTime := time.Now()

	p.logger.Printf("=== Request Details ===")
	p.logger.Printf("Method: %s", r.Method)
	p.logger.Printf("URL: %s", r.URL.String())
	p.logger.Printf("Host: %s", r.Host)
	p.logger.Printf("RemoteAddr: %s", r.RemoteAddr)
	p.logger.Printf("Headers: %v", r.Header)
	p.logger.Printf("=====================")

	// Handle CONNECT method for HTTPS proxying
	if r.Method == "CONNECT" {
		p.logger.Printf("Handling CONNECT request")
		p.handleConnect(w, r)
		p.logger.Printf("CONNECT request completed in %v", time.Since(startTime))
		return
	}

	if p.shouldRouteToGateway(r.Host) {
		p.logger.Printf("Routing %s to gateway (MCP host)", r.Host)
		p.routeToGateway(w, r)
	} else {
		p.logger.Printf("Host %s not in MCP host list, forwarding directly", r.Host)
		p.forwardDirectly(w, r)
	}

	p.logger.Printf("Request completed in %v", time.Since(startTime))
}

// shouldRouteToGateway checks if the request should be routed to the gateway
func (p *SimpleProxy) shouldRouteToGateway(host string) bool {
	// Remove port from host if present
	hostWithoutPort := strings.Split(host, ":")[0]

	p.logger.Printf("shouldRouteToGateway: checking host '%s' (without port: '%s')", host, hostWithoutPort)
	p.logger.Printf("Configured MCP hosts: %v", p.config.MCPHosts)

	for _, mcpHost := range p.config.MCPHosts {
		p.logger.Printf("Comparing '%s' with MCP host '%s'", hostWithoutPort, mcpHost)
		if strings.Contains(hostWithoutPort, mcpHost) || hostWithoutPort == mcpHost {
			p.logger.Printf("Host '%s' matches MCP host '%s' - allowing", hostWithoutPort, mcpHost)
			return true
		}
	}

	p.logger.Printf("Host '%s' does not match any MCP hosts - blocking", hostWithoutPort)
	return false
}

// handleConnect handles HTTPS CONNECT requests
func (p *SimpleProxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}

	p.logger.Printf("CONNECT request - Host: '%s', URL.Host: '%s'", r.Host, r.URL.Host)
	p.logger.Printf("Checking if host '%s' should be routed to gateway", host)

	if !p.shouldRouteToGateway(host) {
		p.logger.Printf("CONNECT to %s - forwarding directly (non-MCP host)", host)
		p.handleDirectConnect(w, r)
		return
	}

	p.logger.Printf("CONNECT to %s - routing through gateway", host)

	// For CONNECT requests to MCP hosts, we need to establish a tunnel to the gateway
	// and let it handle the SSL termination and forwarding
	gatewayHost := p.gatewayURL.Host
	if !strings.Contains(gatewayHost, ":") {
		if p.gatewayURL.Scheme == "https" {
			gatewayHost += ":443"
		} else {
			gatewayHost += ":80"
		}
	}

	// Connect to the gateway
	destConn, err := net.Dial("tcp", gatewayHost)
	if err != nil {
		p.logger.Printf("Failed to connect to gateway %s: %v", gatewayHost, err)
		http.Error(w, "Gateway unavailable", http.StatusBadGateway)
		return
	}
	defer destConn.Close()

	// Prepare headers for the gateway
	headers := []string{
		fmt.Sprintf("CONNECT %s HTTP/1.1", host),
		fmt.Sprintf("Host: %s", host),
		fmt.Sprintf("X-Original-Host: %s", host),
	}

	// Add JWT if authentication is available
	if p.authManager != nil {
		idToken, err := p.authManager.GetCurrentIDToken()
		if err != nil {
			p.logger.Printf("Warning: Could not get ID token for CONNECT request: %v", err)
		} else {
			headers = append(headers, fmt.Sprintf("Authorization: Bearer %s", idToken))
			p.logger.Printf("Injected JWT for CONNECT request (token: %s...)", idToken[:20])
		}
	}

	// Add empty line to end headers
	headers = append(headers, "")

	// Send CONNECT request to gateway with headers
	connectReq := strings.Join(headers, "\r\n")
	if _, err := destConn.Write([]byte(connectReq)); err != nil {
		p.logger.Printf("Failed to send CONNECT to gateway: %v", err)
		http.Error(w, "Gateway error", http.StatusBadGateway)
		return
	}

	// Hijack the client connection
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "Hijacking not supported", http.StatusInternalServerError)
		return
	}

	clientConn, _, err := hijacker.Hijack()
	if err != nil {
		p.logger.Printf("Failed to hijack connection: %v", err)
		return
	}
	defer clientConn.Close()

	// Send 200 Connection Established to client
	if _, err := clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		p.logger.Printf("Failed to send 200 response: %v", err)
		return
	}

	// Start bidirectional copying
	go p.copyData(destConn, clientConn, "gateway->client")
	p.copyData(clientConn, destConn, "client->gateway")
}

// handleDirectConnect handles CONNECT requests for non-MCP hosts
func (p *SimpleProxy) handleDirectConnect(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}

	p.logger.Printf("Establishing direct CONNECT tunnel to %s", host)

	// Connect directly to the destination
	destConn, err := net.Dial("tcp", host)
	if err != nil {
		p.logger.Printf("Failed to connect to %s: %v", host, err)
		http.Error(w, "Connection failed", http.StatusBadGateway)
		return
	}
	defer destConn.Close()

	// Hijack the client connection
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "Hijacking not supported", http.StatusInternalServerError)
		return
	}

	clientConn, _, err := hijacker.Hijack()
	if err != nil {
		p.logger.Printf("Failed to hijack connection: %v", err)
		return
	}
	defer clientConn.Close()

	// Send 200 Connection Established to client
	if _, err := clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		p.logger.Printf("Failed to send 200 response: %v", err)
		return
	}

	// Start bidirectional copying
	go p.copyData(destConn, clientConn, "destination->client")
	p.copyData(clientConn, destConn, "client->destination")
}

// copyData copies data between connections with logging
func (p *SimpleProxy) copyData(dst, src net.Conn, direction string) {
	defer dst.Close()
	defer src.Close()

	written, err := io.Copy(dst, src)
	if err != nil && !strings.Contains(err.Error(), "use of closed network connection") {
		p.logger.Printf("Copy error (%s): %v", direction, err)
	} else {
		p.logger.Printf("Copy complete (%s): %d bytes", direction, written)
	}
}
func (p *SimpleProxy) routeToGateway(w http.ResponseWriter, r *http.Request) {
	// Store original host for the gateway to use for routing
	originalHost := r.Host

	// Create a copy of the request to modify
	proxyReq := r.Clone(r.Context())

	// Update the request to point to the gateway
	proxyReq.URL.Scheme = p.gatewayURL.Scheme
	proxyReq.URL.Host = p.gatewayURL.Host
	proxyReq.Host = p.gatewayURL.Host

	// Add headers for the gateway to understand the original request
	proxyReq.Header.Set("X-Original-Host", originalHost)
	proxyReq.Header.Set("X-Forwarded-Host", originalHost)
	proxyReq.Header.Set("X-Forwarded-Proto", "https")

	// Inject JWT if authentication is available
	if p.authManager != nil {
		idToken, err := p.authManager.GetCurrentIDToken()
		if err != nil {
			p.logger.Printf("Warning: Could not get ID token for request: %v", err)
		} else {
			proxyReq.Header.Set("Authorization", "Bearer "+idToken)
			p.logger.Printf("Injected JWT for user (token: %s...)", idToken[:20])
		}
	} else {
		p.logger.Printf("No auth manager available - sending request without JWT")
	}

	// Log the forwarded request details
	p.logger.Printf("Forwarding to gateway: %s %s", proxyReq.Method, proxyReq.URL.String())
	p.logger.Printf("Original host: %s", originalHost)
	p.logger.Printf("Headers: Authorization=%s, X-Original-Host=%s",
		proxyReq.Header.Get("Authorization"), proxyReq.Header.Get("X-Original-Host"))

	// Create reverse proxy
	proxy := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			// Director function is called to modify the request
			// We've already modified proxyReq above
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			p.logger.Printf("Gateway proxy error: %v", err)
			http.Error(w, "Gateway unavailable", http.StatusBadGateway)
		},
		ModifyResponse: func(resp *http.Response) error {
			p.logger.Printf("Gateway response: %d %s", resp.StatusCode, resp.Status)
			return nil
		},
	}

	// Use our modified request
	proxy.ServeHTTP(w, proxyReq)
}

// forwardDirectly forwards non-MCP hosts directly to their destination
func (p *SimpleProxy) forwardDirectly(w http.ResponseWriter, r *http.Request) {
	// For non-MCP hosts, just forward the request directly
	// This allows the proxy to work as a general proxy for development
	p.logger.Printf("Forwarding %s %s directly to destination", r.Method, r.URL.String())

	// Create a simple reverse proxy to the original destination
	proxy := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			// Keep the original request as-is
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			p.logger.Printf("Direct forward error: %v", err)
			http.Error(w, "Forwarding failed", http.StatusBadGateway)
		},
	}

	proxy.ServeHTTP(w, r)
}

// loadConfig loads configuration from a JSON file
func loadConfig(filename string) (*Config, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to open config file: %w", err)
	}
	defer file.Close()

	var config Config
	decoder := json.NewDecoder(file)
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("failed to decode config: %w", err)
	}

	// Validate required fields
	if config.ProxyPort == 0 {
		config.ProxyPort = 8080 // Default port
	}
	if config.GatewayURL == "" {
		return nil, fmt.Errorf("gateway_url is required")
	}
	if len(config.MCPHosts) == 0 {
		return nil, fmt.Errorf("mcp_hosts list cannot be empty")
	}

	return &config, nil
}

// createDefaultConfig creates a default configuration file
func createDefaultConfig(filename string) error {
	defaultConfig := Config{
		ProxyPort: 9090,
		MCPHosts: []string{
			"mcp.github.com",
			"api.anthropic.com",
			"mcp.openai.com",
		},
		GatewayURL: "https://agentgateway.dev",
		LogLevel:   "info",
		OAuth: &AuthConfig{
			ClientID:     "your-client-id",
			ClientSecret: "your-client-secret",
			IssuerURL:    "https://your-identity-provider.com",
			Scopes:       "openid profile email",
		},
	}

	file, err := os.Create(filename)
	if err != nil {
		return fmt.Errorf("failed to create config file: %w", err)
	}
	defer file.Close()

	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(defaultConfig); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	return nil
}

// cleanTokens removes existing tokens and forces fresh authentication
func (p *SimpleProxy) cleanTokens() error {
	if p.authManager != nil {
		return p.authManager.cleanTokens()
	}
	return nil
}

// healthCheck provides a simple health check endpoint
func (p *SimpleProxy) healthCheck(w http.ResponseWriter, r *http.Request) {
	response := map[string]interface{}{
		"status":      "healthy",
		"gateway_url": p.config.GatewayURL,
		"mcp_hosts":   p.config.MCPHosts,
		"proxy_port":  p.config.ProxyPort,
		"timestamp":   time.Now().Unix(),
	}

	// Add authentication status
	if p.authManager != nil {
		authStatus := "unauthenticated"
		jwtStatus := "not_available"

		if p.authManager.hasValidTokens() {
			authStatus = "authenticated"

			// Check if we can get an ID token
			if idToken, err := p.authManager.GetIDToken(); err == nil {
				jwtStatus = "available"
				response["jwt_preview"] = idToken[:20] + "..."
			} else {
				jwtStatus = "error"
				response["jwt_error"] = err.Error()
			}
		}

		response["auth_status"] = authStatus
		response["jwt_status"] = jwtStatus
		response["oauth_enabled"] = true
	} else {
		response["oauth_enabled"] = false
		response["jwt_status"] = "disabled"
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

func main() {
	// Parse command line flags
	var cleanMode bool
	flag.BoolVar(&cleanMode, "clean", false, "Remove existing tokens and force re-authentication")
	flag.Parse()

	configFile := "proxy-config.json"

	// Check if config file exists, create default if not
	if _, err := os.Stat(configFile); os.IsNotExist(err) {
		fmt.Printf("Config file %s not found, creating default...\n", configFile)
		if err := createDefaultConfig(configFile); err != nil {
			log.Fatalf("Failed to create default config: %v", err)
		}
		fmt.Printf("Default config created at %s. Please review and modify as needed.\n", configFile)
	}

	// Load configuration
	config, err := loadConfig(configFile)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	// Create proxy
	proxy, err := NewSimpleProxy(config)
	if err != nil {
		log.Fatalf("Failed to create proxy: %v", err)
	}

	// Handle clean mode
	if cleanMode {
		fmt.Printf("=== Clean Mode Enabled ===\n")
		if err := proxy.cleanTokens(); err != nil {
			fmt.Printf("Warning: Failed to clean tokens: %v\n", err)
		} else {
			fmt.Printf("✅ Existing tokens removed\n")
		}
		fmt.Printf("Forcing fresh authentication...\n\n")
	}

	// Perform authentication if OAuth is configured
	if config.OAuth != nil {
		fmt.Printf("=== OAuth Authentication ===\n")
		if err := proxy.authManager.Authenticate(); err != nil {
			log.Fatalf("Authentication failed: %v", err)
		}
		fmt.Printf("Authentication completed successfully!\n\n")
	}

	// Set up HTTP server with routes
	mux := http.NewServeMux()

	// Health check endpoint - handle locally, don't proxy
	mux.HandleFunc("/health", proxy.healthCheck)

	// Test endpoint to verify proxy is working
	mux.HandleFunc("/test", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "Proxy is working! Method: %s, Host: %s", r.Method, r.Host)
	})

	// Create custom handler that checks method first
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "CONNECT" {
			proxy.handleConnect(w, r)
		} else {
			proxy.ServeHTTP(w, r)
		}
	})

	server := &http.Server{
		Addr:         fmt.Sprintf(":%d", config.ProxyPort),
		Handler:      handler,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// Print startup information
	fmt.Printf("=== MCP Proxy Phase 3 ===\n")
	fmt.Printf("Proxy listening on port %d\n", config.ProxyPort)
	fmt.Printf("Gateway URL: %s\n", config.GatewayURL)
	fmt.Printf("MCP Hosts: %v\n", config.MCPHosts)
	if config.OAuth != nil {
		fmt.Printf("OAuth: Enabled (Issuer: %s)\n", config.OAuth.IssuerURL)
		fmt.Printf("JWT Injection: Enabled\n")
	} else {
		fmt.Printf("OAuth: Disabled\n")
		fmt.Printf("JWT Injection: Disabled\n")
	}
	fmt.Printf("Health check available at http://localhost:%d/health\n", config.ProxyPort)
	fmt.Printf("\nUsage:\n")
	fmt.Printf("  ./mcp-proxy          - Start with existing tokens\n")
	fmt.Printf("  ./mcp-proxy --clean  - Remove tokens and re-authenticate\n")
	fmt.Printf("\nTo test the proxy:\n")
	fmt.Printf("curl -x http://localhost:%d http://mcp.github.com/test\n", config.ProxyPort)
	fmt.Printf("curl -x http://localhost:%d https://api.anthropic.com/test\n", config.ProxyPort)
	fmt.Printf("========================\n\n")

	// Start server
	log.Printf("Starting proxy server on :%d", config.ProxyPort)
	if err := server.ListenAndServe(); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}
