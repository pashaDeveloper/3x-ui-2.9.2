package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func TestCentralBotPairPollAndDisconnect(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XUI_DB_FOLDER", dir)
	if err := database.InitDB(filepath.Join(dir, "test.db")); err != nil {
		t.Fatal(err)
	}
	var admin model.User
	if err := database.GetDB().Where("is_superuser = ?", true).First(&admin).Error; err != nil {
		t.Fatal(err)
	}

	const code = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const jobID = "bbbbbbbbbbbbbbbbbbbbbbbb"
	results := make(chan centralBotResult, 1)
	var registeredKey string
	hub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch r.URL.Path {
		case "/v1/pair/3x-ui":
			var body map[string]string
			digest := sha256.Sum256([]byte(key))
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(key) != 64 ||
				body["keyHash"] != hex.EncodeToString(digest[:]) || body["code"] != code {
				http.Error(w, "invalid pairing", http.StatusBadRequest)
				return
			}
			registeredKey = key
			json.NewEncoder(w).Encode(map[string]any{"panelId": "1234abcd", "owner": "123", "protocol": 1, "type": "3x-ui"})
		case "/v1/poll":
			if key != registeredKey {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"protocol": 1, "job": centralBotJob{ID: jobID, ChatID: "123", Callback: "/inbounds"}})
		case "/v1/result":
			var result centralBotResult
			if key != registeredKey || json.NewDecoder(r.Body).Decode(&result) != nil {
				http.Error(w, "invalid result", http.StatusBadRequest)
				return
			}
			results <- result
		case "/v1/disconnect":
			if key != registeredKey {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			registeredKey = ""
		default:
			http.NotFound(w, r)
		}
	}))
	defer hub.Close()
	previousClient := centralBotHTTP
	centralBotHTTP = hub.Client()
	t.Cleanup(func() { centralBotHTTP = previousClient })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := PairCentralBot(ctx, admin.Id, hub.URL+"/#"+code, "Test server"); err != nil {
		t.Fatal(err)
	}
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		RunCentralBot(ctx)
	}()
	defer func() {
		cancel()
		<-workerDone
	}()

	select {
	case result := <-results:
		if result.ID != jobID || result.Reply.Text != "No inbounds available." || len(result.Reply.Keyboard) == 0 {
			t.Fatalf("unexpected inbound reply: %+v", result)
		}
	case <-ctx.Done():
		t.Fatal("panel did not return an inbound reply")
	}
	status, err := GetCentralBotStatus()
	if err != nil || !status.Paired || !status.Online || status.Owner != "123" {
		t.Fatalf("unexpected status: %+v, %v", status, err)
	}
	if err := DisconnectCentralBot(ctx); err != nil {
		t.Fatal(err)
	}
	status, err = GetCentralBotStatus()
	if err != nil || status.Paired {
		t.Fatalf("panel is still paired: %+v, %v", status, err)
	}
}
