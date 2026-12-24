package service

import (
	"path/filepath"
	"testing"

	"github.com/mhsanaei/3x-ui/v2/database"
)

func TestBotSubscriptionAddress(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "panel.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDB() })
	oldIP, _ := serverPublicIP.Load().(string)
	oldHost := hostname
	t.Cleanup(func() { serverPublicIP.Store(oldIP); hostname = oldHost })
	hostname = "ubuntu"
	serverPublicIP.Store("203.0.113.12")
	b := &Tgbot{}
	check := func(want string) {
		t.Helper()
		if got, _ := b.buildSubscriptionURLsForID("demo"); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	check("http://203.0.113.12:2096/sub/demo")
	serverPublicIP.Store("2001:db8::1")
	check("http://[2001:db8::1]:2096/sub/demo")
	for _, step := range []struct{ key, value, want string }{
		{"webDomain", "panel.example.com", "http://panel.example.com:2096/sub/demo"},
		{"subDomain", "sub.example.com", "http://sub.example.com:2096/sub/demo"},
		{"subURI", "https://example.com/custom", "https://example.com/custom/demo"},
	} {
		if err := b.settingService.setString(step.key, step.value); err != nil {
			t.Fatal(err)
		}
		check(step.want)
	}
	if got := publicSubscriptionIP("N/A", "ubuntu", "127.0.0.1", "10.0.0.1", "::1"); got != "" {
		t.Fatalf("unexpected public IP %q", got)
	}
}
