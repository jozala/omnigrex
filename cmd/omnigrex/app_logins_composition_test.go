package main

// Phase-two V2 review fix round 2, guard J2: the composition gives the
// configurable coordinator each Omnigrex App's own bot login. The test runs
// configureGitHub over two App keys and a GitHub that answers GET /app for
// the App whose key signed the JWT, and composes the App logins from the
// configured GitHub services. Since F2e-2 the App logins are the GitHub
// provider's, which the coordinator is composed with (plan section 3.14).
//
// Expected API, written before it exists:
//
//	// withAppLogins returns config with the bot logins of the Omnigrex Apps
//	// that the GitHub provider takes: Apps, both Apps' logins,
//	// DeveloperLogin, the Developer App's, and ReviewerLogin, the Reviewer
//	// App's, each resolved from that App's own identity.
//	func (github *configuredGitHub) withAppLogins(config githubprovider.Config) githubprovider.Config
//
// run composes the provider's Config through it, so the guard covers the
// production wiring: a swapped Developer and Reviewer login, swapped App
// signers, or an App missing from Apps fails it.

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jozala/omnigrex/internal/config"
	githubprovider "github.com/jozala/omnigrex/internal/provider/github"
)

// authenticatingGitHub answers GET /app for the App whose registered key
// signed the request's App JWT, as GitHub does.
type authenticatingGitHub struct {
	keys  map[int64]*rsa.PublicKey
	slugs map[int64]string
}

func (github authenticatingGitHub) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet || request.URL.Path != "/app" {
		http.NotFound(writer, request)
		return
	}
	id, ok := github.verify(strings.TrimPrefix(request.Header.Get("Authorization"), "Bearer "))
	if !ok {
		http.Error(writer, `{"message":"A JSON web token could not be decoded"}`, http.StatusUnauthorized)
		return
	}
	writer.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(writer).Encode(map[string]any{"id": id, "slug": github.slugs[id], "events": []string{}, "permissions": map[string]string{}})
}

// verify returns the App that signed jwt.
func (github authenticatingGitHub) verify(jwt string) (int64, bool) {
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		return 0, false
	}
	encoded, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0, false
	}
	var claims struct {
		Issuer int64 `json:"iss"`
	}
	if json.Unmarshal(encoded, &claims) != nil {
		return 0, false
	}
	key, found := github.keys[claims.Issuer]
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if !found || err != nil {
		return 0, false
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) != nil {
		return 0, false
	}
	return claims.Issuer, true
}

// writeAppKey writes a new App private key to directory and returns its
// path and public key.
func writeAppKey(t *testing.T, directory, name string) (string, *rsa.PublicKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, &key.PublicKey
}

func TestTheCoordinatorTakesEachAppsOwnLogin(t *testing.T) {
	const developerID, reviewerID = 101, 102
	directory := t.TempDir()
	developerKey, developerPublic := writeAppKey(t, directory, "developer.pem")
	reviewerKey, reviewerPublic := writeAppKey(t, directory, "reviewer.pem")
	secret := filepath.Join(directory, "webhook-secret")
	if err := os.WriteFile(secret, []byte("webhook-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	github := httptest.NewServer(authenticatingGitHub{
		keys:  map[int64]*rsa.PublicKey{developerID: developerPublic, reviewerID: reviewerPublic},
		slugs: map[int64]string{developerID: "acme-developer", reviewerID: "acme-reviewer"},
	})
	t.Cleanup(github.Close)
	settings := config.Config{
		GitHubAPIURL:         github.URL,
		GitHubDeveloperAppID: developerID, GitHubDeveloperPrivateKeyFile: developerKey,
		GitHubReviewerAppID: reviewerID, GitHubReviewerPrivateKeyFile: reviewerKey,
		GitHubWebhookSecretFile: secret,
	}
	services, err := configureGitHub(settings, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("configureGitHub() error = %v", err)
	}

	composed := services.withAppLogins(githubprovider.Config{})
	if composed.Apps == nil || composed.DeveloperLogin == nil || composed.ReviewerLogin == nil {
		t.Fatalf("composed App logins = Apps %t, DeveloperLogin %t, ReviewerLogin %t, want all three",
			composed.Apps != nil, composed.DeveloperLogin != nil, composed.ReviewerLogin != nil)
	}
	ctx := context.Background()
	if login, err := composed.DeveloperLogin(ctx); err != nil || login != "acme-developer[bot]" {
		t.Errorf("DeveloperLogin() = %q, %v, want the Developer App's bot login", login, err)
	}
	if login, err := composed.ReviewerLogin(ctx); err != nil || login != "acme-reviewer[bot]" {
		t.Errorf("ReviewerLogin() = %q, %v, want the Reviewer App's bot login", login, err)
	}
	logins, err := composed.Apps(ctx)
	if err != nil || !slices.Equal(slices.Sorted(slices.Values(logins)), []string{"acme-developer[bot]", "acme-reviewer[bot]"}) {
		t.Errorf("Apps() = %q, %v, want the bot logins of both Apps", logins, err)
	}
}
