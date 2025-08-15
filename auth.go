package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// AuthConfig represents OAuth configuration
type AuthConfig struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	IssuerURL    string `json:"issuer_url"`
	Scopes       string `json:"scopes"`
}

// TokenInfo represents stored token information
type TokenInfo struct {
	AccessToken  string    `json:"access_token"`
	TokenType    string    `json:"token_type"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
	IDToken      string    `json:"id_token"`
}

// DeviceAuthResponse represents the device authorization response
type DeviceAuthResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// AuthManager handles OAuth authentication and token management
type AuthManager struct {
	config        *AuthConfig
	oauth2Config  *oauth2.Config
	provider      *oidc.Provider
	tokenPath     string
	logger        *log.Logger
	deviceAuthURL string
	tokenURL      string
}

// NewAuthManager creates a new authentication manager
func NewAuthManager(config *AuthConfig, logger *log.Logger) (*AuthManager, error) {
	// Set default scopes if not provided
	if config.Scopes == "" {
		config.Scopes = "openid profile email"
	}

	// Create OIDC provider
	ctx := context.Background()
	provider, err := oidc.NewProvider(ctx, config.IssuerURL)
	if err != nil {
		return nil, fmt.Errorf("failed to create OIDC provider: %w", err)
	}

	// Manually construct the URLs since go-oidc doesn't include device auth
	deviceAuthURL := config.IssuerURL + "/protocol/openid-connect/auth/device"
	tokenURL := config.IssuerURL + "/protocol/openid-connect/token"

	logger.Printf("Using device auth URL: %s", deviceAuthURL)
	logger.Printf("Using token URL: %s", tokenURL)

	// Create OAuth2 config
	oauth2Config := &oauth2.Config{
		ClientID:     config.ClientID,
		ClientSecret: config.ClientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:  provider.Endpoint().AuthURL,
			TokenURL: provider.Endpoint().TokenURL,
		},
		Scopes: strings.Split(config.Scopes, " "),
	}

	// Determine token storage path
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("failed to get home directory: %w", err)
	}
	tokenPath := filepath.Join(homeDir, ".mcp-proxy", "tokens.json")

	// Ensure directory exists
	if err := os.MkdirAll(filepath.Dir(tokenPath), 0700); err != nil {
		return nil, fmt.Errorf("failed to create token directory: %w", err)
	}

	return &AuthManager{
		config:        config,
		oauth2Config:  oauth2Config,
		provider:      provider,
		tokenPath:     tokenPath,
		logger:        logger,
		deviceAuthURL: deviceAuthURL,
		tokenURL:      tokenURL,
	}, nil
}

// Authenticate performs OAuth device code flow
func (am *AuthManager) Authenticate() error {
	ctx := context.Background()

	// Check if we have valid tokens first
	if am.hasValidTokens() {
		am.logger.Printf("Using existing valid tokens")
		return nil
	}

	am.logger.Printf("Starting OAuth device code flow...")

	// Step 1: Request device authorization
	deviceAuth, err := am.requestDeviceAuthorization(ctx)
	if err != nil {
		return fmt.Errorf("failed to request device authorization: %w", err)
	}

	// Display user instructions
	fmt.Printf("\n=== OAuth Authentication Required ===\n")
	fmt.Printf("Please visit: %s\n", deviceAuth.VerificationURIComplete)
	fmt.Printf("Or go to: %s and enter code: %s\n", deviceAuth.VerificationURI, deviceAuth.UserCode)
	fmt.Printf("Code expires in: %d seconds\n", deviceAuth.ExpiresIn)
	fmt.Printf("Waiting for authentication...\n\n")

	// Step 2: Exchange device code for tokens
	_, err = am.exchangeDeviceCodeForTokens(ctx, deviceAuth)
	if err != nil {
		return fmt.Errorf("failed to exchange device code for tokens: %w", err)
	}

	// Tokens are already stored in exchangeDeviceCodeForTokens
	am.logger.Printf("Authentication successful!")
	fmt.Printf("✅ Authentication successful!\n\n")
	return nil
}

// requestDeviceAuthorization requests device authorization from Keycloak
func (am *AuthManager) requestDeviceAuthorization(ctx context.Context) (*DeviceAuthResponse, error) {
	data := url.Values{}
	data.Set("client_id", am.config.ClientID)
	data.Set("client_secret", am.config.ClientSecret)
	data.Set("scope", am.config.Scopes)

	req, err := http.NewRequestWithContext(ctx, "POST", am.deviceAuthURL, strings.NewReader(data.Encode()))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("device authorization failed: %d - %s", resp.StatusCode, string(body))
	}

	var deviceAuth DeviceAuthResponse
	if err := json.Unmarshal(body, &deviceAuth); err != nil {
		return nil, fmt.Errorf("failed to parse device auth response: %w", err)
	}

	return &deviceAuth, nil
}

// exchangeDeviceCodeForTokens exchanges device code for tokens
func (am *AuthManager) exchangeDeviceCodeForTokens(ctx context.Context, deviceAuth *DeviceAuthResponse) (*oauth2.Token, error) {
	data := url.Values{}
	data.Set("grant_type", "urn:ietf:params:oauth:grant-type:device_code")
	data.Set("client_id", am.config.ClientID)
	data.Set("client_secret", am.config.ClientSecret)
	data.Set("device_code", deviceAuth.DeviceCode)

	// Poll for tokens with exponential backoff
	maxAttempts := 20
	interval := time.Duration(deviceAuth.Interval) * time.Second
	if interval == 0 {
		interval = 5 * time.Second // Default to 5 seconds if not specified
	}

	for attempt := 0; attempt < maxAttempts; attempt++ {
		am.logger.Printf("Polling for tokens, attempt %d/%d", attempt+1, maxAttempts)

		req, err := http.NewRequestWithContext(ctx, "POST", am.tokenURL, strings.NewReader(data.Encode()))
		if err != nil {
			return nil, fmt.Errorf("failed to create token request: %w", err)
		}

		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		client := &http.Client{Timeout: 30 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("failed to send token request: %w", err)
		}

		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("failed to read token response: %w", err)
		}

		if resp.StatusCode == http.StatusOK {
			// Success! Parse the token response
			var tokenResp map[string]interface{}
			if err := json.Unmarshal(body, &tokenResp); err != nil {
				return nil, fmt.Errorf("failed to parse token response: %w", err)
			}

			// Convert to oauth2.Token
			token := &oauth2.Token{
				AccessToken:  tokenResp["access_token"].(string),
				TokenType:    tokenResp["token_type"].(string),
				RefreshToken: getStringValue(tokenResp, "refresh_token"),
			}

			// Set expiry
			if expiresIn, ok := tokenResp["expires_in"].(float64); ok {
				token.Expiry = time.Now().Add(time.Duration(expiresIn) * time.Second)
			}

			// Store tokens with raw response to extract ID token
			if err := am.storeTokens(token, tokenResp); err != nil {
				return nil, fmt.Errorf("failed to store tokens: %w", err)
			}

			return token, nil
		}

		// Handle different error responses
		var errorResp map[string]interface{}
		if err := json.Unmarshal(body, &errorResp); err == nil {
			errorType := getStringValue(errorResp, "error")

			switch errorType {
			case "authorization_pending":
				am.logger.Printf("Authorization pending, waiting %v before next attempt", interval)
				time.Sleep(interval)
				continue
			case "slow_down":
				am.logger.Printf("Slow down, increasing interval to %v", interval*2)
				interval *= 2
				time.Sleep(interval)
				continue
			case "expired_token":
				return nil, fmt.Errorf("device code expired")
			case "access_denied":
				return nil, fmt.Errorf("access denied by user")
			default:
				return nil, fmt.Errorf("token exchange failed: %s - %s", errorType, getStringValue(errorResp, "error_description"))
			}
		}

		// If we can't parse the error, just wait and retry
		am.logger.Printf("Unexpected response %d, waiting %v before retry", resp.StatusCode, interval)
		time.Sleep(interval)
	}

	return nil, fmt.Errorf("max attempts reached without success")
}

// getStringValue safely extracts string values from JSON responses
func getStringValue(data map[string]interface{}, key string) string {
	if val, ok := data[key].(string); ok {
		return val
	}
	return ""
}

// GetValidToken returns a valid access token, refreshing if necessary
func (am *AuthManager) GetValidToken() (string, error) {
	if !am.hasValidTokens() {
		if err := am.Authenticate(); err != nil {
			return "", fmt.Errorf("authentication failed: %w", err)
		}
	}

	tokens, err := am.loadTokens()
	if err != nil {
		return "", fmt.Errorf("failed to load tokens: %w", err)
	}

	// Check if token needs refresh
	if time.Until(tokens.ExpiresAt) < 5*time.Minute {
		am.logger.Printf("Token expires soon, refreshing...")
		if err := am.refreshTokens(tokens.RefreshToken); err != nil {
			am.logger.Printf("Token refresh failed, re-authenticating: %v", err)
			if err := am.Authenticate(); err != nil {
				return "", fmt.Errorf("re-authentication failed: %w", err)
			}
			tokens, err = am.loadTokens()
			if err != nil {
				return "", fmt.Errorf("failed to load refreshed tokens: %w", err)
			}
		}
	}

	return tokens.AccessToken, nil
}

// hasValidTokens checks if we have valid stored tokens
func (am *AuthManager) hasValidTokens() bool {
	tokens, err := am.loadTokens()
	if err != nil {
		return false
	}

	// Check if token is expired (with 5 minute buffer)
	return time.Until(tokens.ExpiresAt) > 5*time.Minute
}

// storeTokens saves tokens to disk
func (am *AuthManager) storeTokens(token *oauth2.Token, rawResponse map[string]interface{}) error {
	// Extract ID token from raw response
	var idToken string
	if idTokenRaw, ok := rawResponse["id_token"]; ok {
		if idTokenStr, ok := idTokenRaw.(string); ok {
			idToken = idTokenStr
		}
	}

	tokenInfo := &TokenInfo{
		AccessToken:  token.AccessToken,
		TokenType:    token.TokenType,
		RefreshToken: token.RefreshToken,
		ExpiresAt:    token.Expiry,
		IDToken:      idToken,
	}

	data, err := json.MarshalIndent(tokenInfo, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal tokens: %w", err)
	}

	if err := os.WriteFile(am.tokenPath, data, 0600); err != nil {
		return fmt.Errorf("failed to write token file: %w", err)
	}

	return nil
}

// loadTokens loads tokens from disk
func (am *AuthManager) loadTokens() (*TokenInfo, error) {
	data, err := os.ReadFile(am.tokenPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read token file: %w", err)
	}

	var tokenInfo TokenInfo
	if err := json.Unmarshal(data, &tokenInfo); err != nil {
		return nil, fmt.Errorf("failed to unmarshal tokens: %w", err)
	}

	return &tokenInfo, nil
}

// refreshTokens refreshes the access token using the refresh token
func (am *AuthManager) refreshTokens(refreshToken string) error {
	ctx := context.Background()

	token := &oauth2.Token{
		RefreshToken: refreshToken,
	}

	newToken, err := am.oauth2Config.TokenSource(ctx, token).Token()
	if err != nil {
		return fmt.Errorf("failed to refresh token: %w", err)
	}

	if err := am.storeTokens(newToken, nil); err != nil { // Pass nil for rawResponse as it's not available here
		return fmt.Errorf("failed to store refreshed tokens: %w", err)
	}

	am.logger.Printf("Token refreshed successfully")
	return nil
}

// cleanTokens removes existing tokens and forces fresh authentication
func (am *AuthManager) cleanTokens() error {
	// Remove the token file if it exists
	if _, err := os.Stat(am.tokenPath); err == nil {
		if err := os.Remove(am.tokenPath); err != nil {
			return fmt.Errorf("failed to remove token file: %w", err)
		}
		am.logger.Printf("Existing tokens removed from %s", am.tokenPath)
	} else if os.IsNotExist(err) {
		am.logger.Printf("No existing tokens found to clean")
	} else {
		return fmt.Errorf("failed to check token file: %w", err)
	}
	return nil
}

// GetIDToken returns the ID token for JWT injection
func (am *AuthManager) GetIDToken() (string, error) {
	tokens, err := am.loadTokens()
	if err != nil {
		return "", fmt.Errorf("failed to load tokens: %w", err)
	}

	if tokens.IDToken == "" {
		return "", fmt.Errorf("no ID token available")
	}

	return tokens.IDToken, nil
}

// GetCurrentIDToken returns the current valid ID token, refreshing if necessary
func (am *AuthManager) GetCurrentIDToken() (string, error) {
	// Ensure we have valid tokens first
	if !am.hasValidTokens() {
		if err := am.Authenticate(); err != nil {
			return "", fmt.Errorf("authentication failed: %w", err)
		}
	}

	return am.GetIDToken()
}
