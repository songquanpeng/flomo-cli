package cli

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/songquanpeng/flomo-cli/internal/auth"
)

func TestSessionRefreshIsSharedByConcurrentClients(t *testing.T) {
	t.Setenv("FLOMO_TOKEN", "")
	var refreshes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/refresh":
			refreshes.Add(1)
			fmt.Fprint(w, `{"code":0,"data":{"auth":{"access_token":"new-access","refresh_token":"new-refresh","expires_in":1800}}}`)
		case "/api/v1/user/me":
			if r.Header.Get("Authorization") != "Bearer new-access" {
				t.Error("profile request did not use the refreshed access token")
			}
			fmt.Fprint(w, `{"code":0,"data":{"slug":"test-user"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	store := auth.NewStore(filepath.Join(t.TempDir(), "auth.json"))
	initial := auth.Credentials{AccessToken: "expired", RefreshToken: "old-refresh", DeviceID: "test-device", APIBase: server.URL}
	ctx := context.Background()
	if err := store.Save(ctx, initial); err != nil {
		t.Fatal(err)
	}
	var requests sync.WaitGroup
	for range 2 {
		client, err := sessionClient(server.URL, store, initial)
		if err != nil {
			t.Fatal(err)
		}
		requests.Add(1)
		go func() {
			defer requests.Done()
			if _, err := client.Me(ctx); err != nil {
				t.Error(err)
			}
		}()
	}
	requests.Wait()
	updated, err := store.Load()
	if err != nil || updated.AccessToken != "new-access" || updated.RefreshToken != "new-refresh" || refreshes.Load() != 1 {
		t.Fatalf("unexpected persisted refresh result or refresh count %d: %v", refreshes.Load(), err)
	}
}
