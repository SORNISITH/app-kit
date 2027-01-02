package appkit

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func open(t *testing.T, more map[string]string, config Config) *Kit {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	env := map[string]string{"DATA_DIR": dir, "SESSION_KEY": strings.Repeat("k", 32), "ADMIN_EMAILS": "root@example.com", "ADMIN_PASSWORD": "password1", "DATABASE_URL": "", "S3_ENDPOINT": "", "SMTP_HOST": "", "PUBLIC_BASE_URL": "", "ALERT_EMAIL": "", "BACKUP_DIR": "", "BACKUP_S3_ENDPOINT": "", "PHONE_LOGIN": "", "HUMAN_CHECK": "", "SHARED_LIMITS": ""}
	for name, value := range more {
		env[name] = value
	}
	for name, value := range env {
		t.Setenv(name, value)
	}
	k, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := k.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return k
}

func call(k *Kit, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	k.Router.ServeHTTP(w, r)
	return w
}

func TestKit(t *testing.T) {
	k := open(t, nil, Config{Name: "Shop", Welcome: "/shop"})
	if err := os.MkdirAll(filepath.Join(k.DataDir, "uploads"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(k.DataDir, "uploads", "a"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := k.Start(nil); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{"/healthz": 200, "/login": 200, "/register": 200, "/nothing": 404} {
		if w := call(k, "GET", path, ""); w.Code != want {
			t.Error(path, w.Code)
		}
	}
	w := call(k, "GET", "/login", "")
	if policy := w.Header().Get("Content-Security-Policy"); !strings.Contains(policy, "script-src 'self'") || regexp.MustCompile(`<script[^>]*>\s*[^<\s]|\son\w+=`).MatchString(w.Body.String()) {
		t.Error("a script in the HTML does not run: ", policy, w.Body)
	}
	if err := k.backup.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	copies, _ := filepath.Glob(filepath.Join(k.DataDir, "backups", "app-*.gz"))
	if _, err := os.Stat(filepath.Join(k.DataDir, "backups", "files", "uploads", "a")); err != nil || len(copies) != 1 {
		t.Error("no backup: ", copies, err)
	}
	last := 0
	for range 40 {
		last = call(k, "POST", "/api/login", "email=a@example.com&password=wrongwrong").Code
	}
	if last != 429 {
		t.Error("no limit for login: ", last)
	}
}

func TestNoSignUp(t *testing.T) {
	k := open(t, nil, Config{NoSignUp: true})
	for path, want := range map[string]int{"/login": 200, "/register": 404} {
		if w := call(k, "GET", path, ""); w.Code != want {
			t.Error(path, w.Code)
		}
	}
}

func TestOneAddress(t *testing.T) {
	k := open(t, map[string]string{"PUBLIC_BASE_URL": "http://localhost:8090"}, Config{Name: "Shop", Welcome: "/shop"})
	for url, want := range map[string]string{
		"http://127.0.0.1:8090/login?a=1": "http://localhost:8090/login?a=1", "http://localhost:8090/login": "",
		"http://127.0.0.1:8090/healthz": "", "http://127.0.0.1:9999/login": "", "http://example.com/login": "",
	} {
		w := httptest.NewRecorder()
		k.Router.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if got := w.Header().Get("Location"); got != want {
			t.Error(url, w.Code, got)
		}
	}
}

func TestPhoneOnTheSameWifi(t *testing.T) {
	k := open(t, map[string]string{"PUBLIC_BASE_URL": "http://192.168.1.5:8090"}, Config{Name: "Shop", Welcome: "/shop"})
	for url, want := range map[string]string{"http://localhost:8090/login?a=1": "http://192.168.1.5:8090/login?a=1", "http://192.168.1.5:8090/login": ""} {
		w := httptest.NewRecorder()
		k.Router.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		if got := w.Header().Get("Location"); got != want {
			t.Error(url, w.Code, got)
		}
	}
	if k.Auth.EnablePasskeys || k.local() {
		t.Error("passkeys or developer pages are on")
	}
}

func TestHumanCheckAndPhone(t *testing.T) {
	k := open(t, map[string]string{"HUMAN_CHECK": "true", "SHARED_LIMITS": "true", "PHONE_LOGIN": "true", "TELEGRAM_GATEWAY_TOKEN": "test"}, Config{})
	if w := call(k, "POST", "/api/register", "email=a@example.com&username=a&password=password1"); w.Code != 403 {
		t.Error("a robot can sign up: ", w.Code)
	}
	if w := call(k, "GET", "/register", ""); !strings.Contains(w.Body.String(), "nz_human") {
		t.Error("no task on the page")
	}
	if w := call(k, "GET", "/login", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "/phone") {
		t.Error("no phone button: ", w.Code)
	}
}

func TestLoadEnv(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(file, []byte("# note\nexport KIT_A='x # y'\nKIT_B=1 # one\nKIT_C=new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KIT_C", "old")
	for _, name := range []string{"KIT_A", "KIT_B"} {
		defer os.Unsetenv(name)
	}
	if err := errors.Join(LoadEnv(file), LoadEnv(file+"none")); err != nil {
		t.Fatal(err)
	}
	if got := EnvOr("KIT_A", "") + "|" + EnvOr("KIT_B", "") + "|" + EnvOr("KIT_C", ""); got != "x # y|1|old" {
		t.Error(got)
	}
}

func TestAlertsSendOneEmail(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	log := slog.New(Alerts(slog.NewTextHandler(io.Discard, nil), nil))
	state := log.Handler().(alerts).state
	state.send = func(text string) error {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, text)
		return errors.New("mail server down")
	}
	log.Info("fine")
	for range 3 {
		log.With("module", "x").Error("broken", "error", "disk full")
	}
	state.last = time.Now().Add(-alertPause)
	log.Error("again")
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	all := strings.Join(sent, "")
	if len(sent) != 2 || !strings.Contains(all, "disk full") || !strings.Contains(all, "last email: 2") {
		t.Fatal(sent)
	}
}

func TestBotName(t *testing.T) {
	answer := `{"ok":true,"result":{"username":"my_shop_bot"}}`
	telegram := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(answer)) }))
	defer telegram.Close()
	t.Setenv("TELEGRAM_BOT_TOKEN", "1:x")
	check := func(name, want string) {
		t.Helper()
		t.Setenv("TELEGRAM_BOT_USERNAME", name)
		if fixBotName(telegram.URL); os.Getenv("TELEGRAM_BOT_USERNAME") != want {
			t.Errorf("%q gives %q, want %q", name, os.Getenv("TELEGRAM_BOT_USERNAME"), want)
		}
	}
	check("My shop", "my_shop_bot")
	check("my-shop", "my_shop_bot")
	check("@other_bot", "@other_bot")
	check("", "")
	answer = `{"ok":false,"error_code":401,"description":"Unauthorized"}`
	check("My shop", "")
}

func TestBackupAway(t *testing.T) {
	sent := make(chan string, 10)
	cloud := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(string(body), "Salted__") {
			sent <- r.Method + " " + r.URL.Path
		}
	}))
	defer cloud.Close()
	env := map[string]string{"BACKUP_S3_ENDPOINT": cloud.URL, "BACKUP_S3_BUCKET": "copies", "BACKUP_S3_ACCESS_KEY": "a", "BACKUP_S3_SECRET_KEY": "b", "BACKUP_PASSWORD": "short"}
	if open(t, env, Config{}).Start(nil) == nil {
		t.Fatal("a short password is fine")
	}
	env["BACKUP_PASSWORD"] = strings.Repeat("secret", 4)
	k := open(t, env, Config{})
	if err := k.Start(nil); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(k.backup.Run(t.Context()), k.backup.Send(t.Context())); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-sent:
		if !strings.HasPrefix(got, "PUT /copies/app-") || !strings.HasSuffix(got, ".db.gz.enc") {
			t.Fatal(got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was sent")
	}
}

func TestMonitor(t *testing.T) {
	before := slog.Default()
	defer slog.SetDefault(before)
	k := open(t, nil, Config{Monitor: true})
	k.Router.GET("/slow", func(c *gin.Context) { slog.Error("payment failed"); c.Status(500) })
	call(k, "GET", "/slow", "")
	if code := call(k, "GET", "/admin/monitor", "").Code; code != 401 && code != 403 {
		t.Errorf("a guest gets %d", code)
	}
	report, err := k.monitor.Report(t.Context(), 7)
	if err != nil || report.Failed != 1 || len(report.Problems) != 1 || report.Problems[0].Message != "payment failed" {
		t.Errorf("report %+v, %v", report, err)
	}
	if code := call(open(t, nil, Config{}), "GET", "/admin/monitor", "").Code; code != 404 {
		t.Errorf("without Monitor: %d", code)
	}
}
