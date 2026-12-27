package appkit

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	ready := map[string]string{"DOMAIN": "shop.test", "ADMIN_EMAILS": "me@shop.test", "SMTP_HOST": "smtp.shop.test", "SMTP_FROM": "app@shop.test"}
	for name, value := range ready {
		t.Setenv(name, value)
	}
	if missing := missingOnline(); len(missing) != 0 {
		t.Error(missing)
	}
	t.Setenv("DOMAIN", "")
	t.Setenv("ADMIN_EMAILS", "owner@example.com")
	t.Setenv("DB_PASSWORD", "@DB_PASSWORD@")
	want := []string{"DOMAIN: shop.example.com", "ADMIN_EMAILS: your own email", "DB_PASSWORD: still has @DB_PASSWORD@"}
	if missing := missingOnline(); !slices.Equal(missing, want) {
		t.Error(missing)
	}
	for _, name := range append(outside, "DATA_DIR") {
		t.Setenv(name, "")
	}
	err := check(func() (*Kit, error) { return nil, errors.New("no key") })
	if err == nil || !strings.Contains(err.Error(), "no key") {
		t.Error(err)
	}
}

func TestSettings(t *testing.T) {
	var page struct{ Title string }
	k := open(t, nil, Config{Settings: []byte(`{"page": {"Title": "Sok"}}`)})
	if err := k.Settings.Read("page", &page); err != nil || page.Title != "Sok" {
		t.Error(page.Title, err)
	}
	if err := k.Start(nil); err != nil {
		t.Error(err)
	}
	k = open(t, nil, Config{Settings: []byte(`{"pag": {"Title": "Sok"}}`)})
	if err := k.Start(nil); err == nil || !strings.Contains(err.Error(), `does not read "pag"`) {
		t.Error(err)
	}
	for url, local := range map[string]bool{"http://localhost:8080": true, "http://127.0.0.1": true, "http://localhost.evil.test": false, "https://shop.test": false} {
		if (&Kit{URL: url}).local() != local {
			t.Error(url)
		}
	}
}

func TestCheckTouchesNothing(t *testing.T) {
	real := t.TempDir()
	for _, name := range outside {
		t.Setenv(name, "real")
	}
	t.Setenv("DATABASE_URL", filepath.Join(real, "real.db"))
	t.Setenv("DB_DSN", "")
	t.Setenv("DB_DIALECT", "")
	t.Setenv("DATA_DIR", real)
	var dir string
	err := check(func() (*Kit, error) {
		for _, name := range outside {
			if os.Getenv(name) != "" {
				t.Error(name, " is still set")
			}
		}
		dir = os.Getenv("DATA_DIR")
		return nil, errors.New("stop")
	})
	if _, gone := os.Stat(dir); err == nil || dir == real || !os.IsNotExist(gone) {
		t.Error(dir, err, gone)
	}
	if files, _ := os.ReadDir(real); len(files) != 0 {
		t.Error("the check wrote to the real folder")
	}
	t.Setenv("DATABASE_URL", "postgres://a:very-secret@127.0.0.1:1/a?sslmode=disable")
	if err := check(func() (*Kit, error) { return nil, nil }); err == nil || !strings.Contains(err.Error(), "does not answer") || strings.Contains(err.Error(), "very-secret") {
		t.Error(err)
	}
}

func TestPrintSettings(t *testing.T) {
	for _, name := range append(outside, "DATA_DIR") {
		t.Setenv(name, "")
	}
	t.Setenv("SESSION_KEY", strings.Repeat("k", 32))
	t.Setenv("PUBLIC_BASE_URL", "http://localhost:8080")
	type app struct{ *Kit }
	var out bytes.Buffer
	err := printSettings(func() (*app, error) {
		k, err := New(Config{Name: "Test", Settings: []byte(`{"mine": {"Max": 7}}`)})
		if err != nil {
			return nil, err
		}
		mine := struct{ Max int }{Max: 3}
		return &app{k}, k.Settings.Read("mine", &mine)
	}, &out)
	if err != nil || !strings.Contains(out.String(), "mine") || !strings.Contains(out.String(), "Max  7") {
		t.Error(out.String(), err)
	}
}
