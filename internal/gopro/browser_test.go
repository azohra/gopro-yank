package gopro

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestGoProAccessTokenStaysWithinGoPro(t *testing.T) {
	t.Parallel()
	token := goProAccessToken([]browserCookie{
		{Name: "gp_access_token", Value: "wrong", Domain: "notgopro.com"},
		{Name: "gp_access_token", Value: "token", Domain: ".gopro.com"},
	})
	if token != "token" {
		t.Fatalf("unexpected GoPro token: %q", token)
	}
}

func TestCaptureBrowserTokenWaitsForLogin(t *testing.T) {
	t.Parallel()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		connection, err := upgrader.Upgrade(writer, request, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = connection.Close() }()
		for call := 1; call <= 2; call++ {
			var req struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			if err := connection.ReadJSON(&req); err != nil {
				t.Error(err)
				return
			}
			if req.Method != "Storage.getCookies" {
				t.Errorf("unexpected method %q", req.Method)
			}
			cookies := []browserCookie{}
			if call == 2 {
				cookies = append(cookies, browserCookie{Name: "gp_access_token", Value: "token", Domain: ".gopro.com"})
			}
			if err := connection.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{"cookies": cookies}}); err != nil {
				t.Error(err)
				return
			}
		}
	}))
	defer server.Close()

	address := "ws" + strings.TrimPrefix(server.URL, "http")
	token, err := captureBrowserToken(context.Background(), address, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "token" {
		t.Fatalf("unexpected login: token=%q", token)
	}
}

func TestCaptureBrowserTokenUnblocksOnContextCancelAndBrowserExit(t *testing.T) {
	t.Parallel()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	stalled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		connection, err := upgrader.Upgrade(writer, request, nil)
		if err != nil {
			return
		}
		defer func() { _ = connection.Close() }()
		var req map[string]any
		_ = connection.ReadJSON(&req)
		<-stalled
	}))
	t.Cleanup(func() {
		close(stalled)
		server.Close()
	})
	address := "ws" + strings.TrimPrefix(server.URL, "http")

	t.Run("context cancel", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()
		_, err := captureBrowserToken(ctx, address, nil)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected deadline exceeded, got %v", err)
		}
	})

	t.Run("browser closed", func(t *testing.T) {
		t.Parallel()
		browserDone := make(chan struct{})
		go func() {
			time.Sleep(60 * time.Millisecond)
			close(browserDone)
		}()
		_, err := captureBrowserToken(context.Background(), address, browserDone)
		if err == nil || !strings.Contains(err.Error(), "sign-in window closed before login completed") {
			t.Fatalf("expected clean window-closed error, got %v", err)
		}
	})
}

func TestFindBrowserErrorAndDarwinVivaldi(t *testing.T) {
	t.Setenv("GOPRO_YANK_BROWSER", "/nonexistent/browser/binary")
	_, err := findBrowser()
	if err == nil || err.Error() != "chrome, edge, brave, vivaldi, or chromium was not found" {
		t.Fatalf("unexpected error: %v", err)
	}

	t.Setenv("GOPRO_YANK_BROWSER", "")
	candidates := browserCandidates()
	if runtime.GOOS == "darwin" {
		foundVivaldi := false
		for _, c := range candidates {
			if strings.Contains(c, "Vivaldi") {
				foundVivaldi = true
				break
			}
		}
		if !foundVivaldi {
			t.Fatalf("macOS browser candidates missing Vivaldi: %v", candidates)
		}
	}
}
