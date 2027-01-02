// Package appkit:
//
//	func main() { appkit.Main(newApp) } // .env, server, clean stop, "seed"
//	kit, err := appkit.New(appkit.Config{Name: "My shop", Welcome: "/shop"})
//	kit.Router.GET("/hello", kit.Auth.RequireAuth(), hello)
//	err = kit.Start(files) // daily backup and jobs, files: fileapi.New(...)
//
// Custom: Config{Roles: roles, OnDelete: deleteData, BeforeRoutes: mountAudit}, .env: DATABASE_URL S3_ENDPOINT SMTP_HOST ALERT_EMAIL BACKUP_DIR PHONE_LOGIN HUMAN_CHECK
package appkit

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"log"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	authapi "github.com/SORNISITH/auth-api"
	"github.com/SORNISITH/auth-api/database/sqlstore"
	"github.com/SORNISITH/auth-api/notify"
	authperm "github.com/SORNISITH/auth-perm"
	authpermui "github.com/SORNISITH/auth-perm-ui"
	authui "github.com/SORNISITH/auth-ui"
	backupapi "github.com/SORNISITH/backup-api"
	dbconnector "github.com/SORNISITH/db-connector"
	devui "github.com/SORNISITH/dev-ui"
	errorui "github.com/SORNISITH/error-ui"
	fileapi "github.com/SORNISITH/file-api"
	guardapi "github.com/SORNISITH/guard-api"
	jobapi "github.com/SORNISITH/job-api"
	mailapi "github.com/SORNISITH/mail-api"
	monitorapi "github.com/SORNISITH/monitor-api"
	phoneapi "github.com/SORNISITH/phone-api"
	settingsapi "github.com/SORNISITH/settings-api"
	telegramapi "github.com/SORNISITH/telegram-api"
	"github.com/gin-gonic/gin"
)

// Config [Public]: what is different in every app; passwords and addresses come from .env.
type Config struct {
	Name         string                                             // "My app" (default), APP_NAME in .env wins
	Welcome      string                                             // "/shop", the page after sign-in
	Roles        []authperm.Role                                    // more roles than authperm.StandardRoles()
	Uploads      []string                                           // []string{"/api/files"} (default), routes for big files
	Scripts      []string                                           // []string{"https://example.com"}: other websites whose scripts may run
	NoSignUp     bool                                               // true: no /register, accounts are made on /admin/roles
	Monitor      bool                                               // true: errors and slow pages on /admin/monitor, for the people of /admin/roles
	Settings     []byte                                             // the file app.config, from go:embed
	Hide         []string                                           // []string{"/i/"}: secret paths, not in the log
	OnDelete     func(ctx context.Context, user authapi.User) error // delete the data of a user
	OnLogin      func(c *gin.Context, user authapi.User)
	LoginHeader  func(c *gin.Context) template.HTML // the navigation of your app on the login pages
	BeforeLogin  func(kit *Kit) error               // middleware for all pages, like themeui; only Router and DB are ready
	BeforeRoutes func(kit *Kit) error               // middleware for all routes after the login pages
}

// Kit [Public]: the connected modules.
type Kit struct {
	Name     string
	DataDir  string   // "./data", DATA_DIR
	URL      string   // "https://shop.example.com", PUBLIC_BASE_URL
	Key      []byte   // SESSION_KEY
	OldKeys  [][]byte // OLD_SESSION_KEYS
	Router   *gin.Engine
	DB       *dbconnector.Connector
	Auth     *authapi.Module
	Perms    *authperm.Module
	Guard    *guardapi.Module
	Jobs     *jobapi.Module
	Mail     *mailapi.Module
	Settings *settingsapi.Module // app.config: Settings.Read("file-ui", &config) before fileui.New(config)
	Store    fileapi.Store       // S3 with S3_ENDPOINT, else {DataDir}/uploads
	dsn      string
	backup   *backupapi.Module
	bot      *telegramapi.Module
	phone    *phoneapi.Module
	monitor  *monitorapi.Module
}

// App [Interface]: a finished app; a struct with an embedded *Kit has it.
type App interface {
	Handler() http.Handler
	Close(ctx context.Context) error
}

// Main [Public]: runs an app until Ctrl+C; "app seed" calls Seed(ctx), "app check" finds mistakes in .env and app.config, "app import x" calls Command(ctx, args), then it stops.
func Main[A App](open func() (A, error)) {
	if err := LoadEnv(".env"); err != nil {
		log.Fatalf("read .env: %v", err)
	}
	if len(os.Args) == 2 && os.Args[1] == "settings" {
		if err := printSettings(open, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "check" {
		if err := check(open); err != nil {
			log.Fatal(err)
		}
		return
	}
	app, err := open()
	if err != nil {
		log.Fatal(err)
	}
	commander, ok := any(app).(interface {
		Command(ctx context.Context, args []string) error
	})
	if seed := len(os.Args) > 1 && os.Args[1] == "seed"; seed || ok && len(os.Args) > 1 {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		err := errors.New("this app has no examples")
		if s, ok := any(app).(interface{ Seed(context.Context) error }); ok && seed {
			err = s.Seed(ctx)
		} else if !seed {
			err = commander.Command(ctx, os.Args[1:])
		}
		if err = errors.Join(err, app.Close(context.Background())); err != nil {
			log.Fatal(err)
		}
		return
	}
	listen := EnvOr("LISTEN", "127.0.0.1:8080")
	server := &http.Server{Addr: listen, Handler: app.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	stopped, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	failed := make(chan error, 1)
	go func() { failed <- server.ListenAndServe() }()
	log.Printf("listening on %s", listen)
	select {
	case err = <-failed:
	case <-stopped.Done():
	}
	// Together less than the 10 seconds that Docker waits.
	if err = errors.Join(err, stopApp(server, app, 5*time.Second, 4*time.Second)); err != nil {
		log.Fatal(err)
	}
}

// stopApp [Private]: waits for open pages, then for running jobs; each has its own time.
func stopApp(server *http.Server, app App, pages, jobs time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), pages)
	defer cancel()
	err := server.Shutdown(ctx)
	ctx, cancel = context.WithTimeout(context.Background(), jobs)
	defer cancel()
	return errors.Join(err, app.Close(ctx))
}

// New [Public]: reads the environment and connects database, email, login, roles and storage.
func New(config Config) (*Kit, error) {
	if config.Name == "" {
		config.Name = "My app"
	}
	if config.Uploads == nil {
		config.Uploads = []string{"/api/files"}
	}
	fixBotName("")
	auth, err := authapi.ConfigFromEnv()
	if err != nil {
		return nil, fmt.Errorf("%w (see .env.example)", err)
	}
	if auth.PublicBaseURL == "" {
		auth.PublicBaseURL = "http://localhost:8080"
	}
	k := &Kit{Name: EnvOr("APP_NAME", config.Name), DataDir: EnvOr("DATA_DIR", "./data"), URL: strings.TrimRight(auth.PublicBaseURL, "/"), Key: auth.SessionKey, OldKeys: auth.OldSessionKeys}
	if k.Mail, err = newMail(k.public()); err != nil {
		return nil, err
	}
	if to := EnvOr("ALERT_EMAIL", ""); to != "" {
		slog.SetDefault(slog.New(Alerts(slog.NewTextHandler(os.Stderr, nil), func(text string) error {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			return k.Mail.Send(ctx, mailapi.Message{To: to, Subject: k.Name + ": error", Text: text})
		})))
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db := dbconnector.ConfigFromEnv()
	if db.Dialect == dbconnector.SQLite && db.DSN == "" {
		db.DSN = filepath.Join(k.DataDir, "app.db")
	}
	k.dsn = db.DSN
	if k.DB, err = dbconnector.Open(ctx, db); err != nil {
		return nil, fmt.Errorf("database (run: make services): %w", err)
	}
	if err := k.connect(ctx, config, auth); err != nil {
		return nil, errors.Join(err, k.Close(ctx))
	}
	return k, nil
}

// public [Private]: true for an https address.
func (k *Kit) public() bool { return strings.HasPrefix(k.URL, "https://") }

// local [Private]: true for an address on this computer.
func (k *Kit) local() bool {
	address, err := url.Parse(k.URL)
	return err == nil && (address.Hostname() == "localhost" || address.Hostname() == "127.0.0.1")
}

// connect [Private]: starts the modules and mounts the login pages.
func (k *Kit) connect(ctx context.Context, config Config, auth authapi.Config) error {
	db, dialect := k.DB.DB, string(k.DB.Dialect)
	if err := k.newRouter(config); err != nil {
		return err
	}
	// first, so that it is on every page; shows only on this computer
	if err := devui.New(devui.Config{Router: k.Router, Dev: k.local()}).Init(); err != nil {
		return err
	}
	k.Settings = settingsapi.New(settingsapi.Config{Router: k.Router, Built: config.Settings, Dev: k.local()})
	if config.BeforeLogin != nil {
		if err := config.BeforeLogin(k); err != nil {
			return err
		}
	}
	if err := errorui.New(errorui.Config{Router: k.Router, Brand: k.Name}).Init(); err != nil {
		return err
	}
	if EnvOr("PHONE_LOGIN", "") == "true" {
		phone, err := k.Phone()
		if err != nil {
			return err
		}
		if phone == nil {
			return errors.New("PHONE_LOGIN needs TELEGRAM_BOT_TOKEN, TELEGRAM_GATEWAY_TOKEN or WHATSAPP_TOKEN")
		}
		auth.Providers = append(auth.Providers, phone)
	}
	theme := EnvOr("THEME", "light")
	auth.Router = k.Router
	auth.Database = sqlstore.New(sqlstore.Config{DB: db, Dialect: sqlstore.Dialect(k.DB.Dialect)})
	auth.UI = authui.New(authui.Config{Header: config.LoginHeader, Style: authui.Style{Theme: theme, Scale: 1}})
	auth.ResetNotifier, auth.ConfirmNotifier = authMail{k.Mail}, authMail{k.Mail}
	auth.EnableAccount, auth.EnablePasskeys, auth.NoSignUp = true, k.public() || k.local(), config.NoSignUp // browsers refuse passkeys on http://192.168.1.5
	auth.OnDelete, auth.OnLogin = config.OnDelete, config.OnLogin
	k.Auth = authapi.New(auth)
	k.Jobs = jobapi.New(jobapi.Config{DB: db, Dialect: dialect, Timeout: 30 * time.Minute}) // a big backup needs time
	k.Perms = authperm.New(authperm.Config{
		Router: k.Router, Auth: k.Auth, DB: db, Dialect: k.DB.Dialect, VerifyUsers: true,
		Roles: append(authperm.StandardRoles(), config.Roles...), DefaultRole: authperm.RoleUser, Admins: auth.AdminEmails, AdminRole: authperm.RoleRoot,
		UI: authpermui.New(authpermui.Config{Prefix: "/admin/roles", Theme: theme, Scale: 1}),
	})
	if err := k.Auth.Init(); err != nil {
		return err
	}
	if config.Welcome != "" {
		k.Auth.Routes.WelcomePage = config.Welcome
	}
	if err := k.createAdmin(ctx, auth.AdminEmails); err != nil {
		return err
	}
	if config.BeforeRoutes != nil {
		if err := config.BeforeRoutes(k); err != nil {
			return err
		}
	}
	if config.Monitor {
		monitor := monitorapi.New(monitorapi.Config{Router: k.Router, DB: db, Dialect: dialect, Admin: k.Perms.Require("perm", authperm.ActManage)})
		if err := monitor.Init(); err != nil {
			return err
		}
		k.monitor = monitor
		slog.SetDefault(slog.New(monitor.Logs(slog.Default().Handler())))
	}
	if err := k.Perms.InitContext(ctx); err != nil {
		return err
	}
	var err error
	k.Store, err = k.storage(ctx)
	return err
}

// Start [Public]: plans the daily backup of the database and the files, and starts the jobs; call it after your own Jobs.Handle and Jobs.Every. more = IDs of files that other modules saved in the Store.
func (k *Kit) Start(files *fileapi.Module, more ...func(ctx context.Context) ([]string, error)) error {
	if err := k.Settings.Init(); err != nil {
		return err
	}
	away, err := offsite()
	if err != nil {
		return err
	}
	dir := EnvOr("BACKUP_DIR", "")
	if dir == "" && (away != nil || k.DB.Dialect == dbconnector.SQLite) {
		dir = filepath.Join(k.DataDir, "backups")
	}
	if dir != "" {
		config := backupapi.Config{DB: k.DB.DB, Dialect: string(k.DB.Dialect), DSN: k.dsn, Dir: dir, Offsite: away, Password: EnvOr("BACKUP_PASSWORD", "")}
		if disk, ok := k.Store.(fileapi.Disk); ok {
			config.Files = []string{disk.Dir}
		} else if files != nil {
			k.Jobs.Every("backup files", 24*time.Hour, func(ctx context.Context) error {
				var ids []string
				for _, list := range more {
					found, err := list(ctx)
					if err != nil {
						return err
					}
					ids = append(ids, found...)
				}
				return files.Copy(ctx, filepath.Join(dir, "files", "uploads"), 7*24*time.Hour, ids...)
			})
		}
		k.backup = backupapi.New(config)
		if err := k.backup.Init(); err != nil {
			return err
		}
		k.Jobs.Every("backup", 24*time.Hour, k.backup.Run)
		if away != nil {
			k.Jobs.Every("backup away", time.Hour, k.backup.Send)
		}
	}
	return k.Jobs.Init()
}

// Handler [Public]: returns the router.
func (k *Kit) Handler() http.Handler { return k.Router }

// Close [Public]: waits for open work and closes the database.
func (k *Kit) Close(ctx context.Context) error {
	var err error
	if k.Jobs != nil {
		err = errors.Join(k.Jobs.Close(ctx), k.Auth.Close(ctx))
	}
	if k.bot != nil {
		k.bot.Close()
	}
	if k.monitor != nil {
		err = errors.Join(err, k.monitor.Close(ctx))
	}
	return errors.Join(err, k.DB.Close())
}

// newRouter [Private]: creates the router with logs, limits and the health check.
func (k *Kit) newRouter(config Config) error {
	k.Router = gin.New()
	if err := k.Router.SetTrustedProxies(EnvList("TRUSTED_PROXIES")); err != nil {
		return fmt.Errorf("TRUSTED_PROXIES: %w", err)
	}
	k.Router.Use(gin.LoggerWithFormatter(func(p gin.LogFormatterParams) string {
		// Without the query, it can hold a secret link.
		path := p.Request.URL.Path
		if path == "/layout-dev/version" && p.StatusCode < 400 {
			return "" // layout-module-app asks each second
		}
		for _, secret := range config.Hide {
			if strings.HasPrefix(path, secret) {
				path = secret + "..."
			}
		}
		return fmt.Sprintf("%s %d %s %s %s\n", p.TimeStamp.Format(time.RFC3339), p.StatusCode, p.Latency, p.Method, path)
	}), gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, err any) {
		slog.Error("panic", "path", c.FullPath(), "error", err, "stack", string(debug.Stack()))
		c.AbortWithStatus(http.StatusInternalServerError)
	}))
	k.Router.Use(compress)
	// A page can load many images, and phones share one address.
	k.Guard = guardapi.New(guardapi.Config{Shared: EnvOr("SHARED_LIMITS", "") == "true", Router: k.Router, DB: k.DB.DB, Dialect: string(k.DB.Dialect), PerMinute: 1500, Burst: 500, HTTPS: k.public(),
		Scripts: append([]string{"'self'"}, config.Scripts...),
		MaxBody: 1 << 20, Uploads: config.Uploads, BlockAfter: 300, OnBlock: func(_ *gin.Context, key string) { slog.Warn("visitor blocked for 10 minutes", "visitor", key) }})
	if err := k.Guard.Init(); err != nil {
		return err
	}
	k.Router.Use(k.guardLogin())
	k.Router.GET("/healthz", func(c *gin.Context) {
		if err := k.DB.Ping(c.Request.Context()); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"ok": false})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	k.Router.Use(k.oneAddress())
	return nil
}

// oneAddress [Private]: sends localhost and 127.0.0.1 to the address in PUBLIC_BASE_URL; sign-in works on one address only.
func (k *Kit) oneAddress() gin.HandlerFunc {
	_, host, _ := strings.Cut(k.URL, "://")
	_, port, _ := strings.Cut(host, ":")
	return func(c *gin.Context) {
		name, at, _ := strings.Cut(c.Request.Host, ":")
		if !k.public() && c.Request.Host != host && at == port && (name == "localhost" || name == "127.0.0.1") && c.Request.Method == http.MethodGet {
			c.Redirect(http.StatusFound, k.URL+c.Request.URL.RequestURI())
			c.Abort()
		}
	}
}

// guardLogin [Private]: limits sign-in and sign-up on all servers together, and stops robots at the sign-up page.
func (k *Kit) guardLogin() gin.HandlerFunc {
	limit, human := k.Guard.Shared("login", guardapi.ByIP, 30, 30), guardapi.Human(k.Key)
	check := EnvOr("HUMAN_CHECK", fmt.Sprint(k.public())) == "true"
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		if check && (path == "/register" || path == "/api/register") {
			human(c)
		}
		if !c.IsAborted() && c.Request.Method == http.MethodPost && slices.Contains([]string{"/api/login", "/api/register", "/api/forget"}, path) {
			limit(c)
		}
	}
}

// Phone [Public]: codes for phone numbers, by the Telegram bot (free) and paid; nil without a bot or token; call it before Start.
func (k *Kit) Phone() (*phoneapi.Module, error) {
	if k.phone != nil {
		return k.phone, nil
	}
	db, dialect := k.DB.DB, string(k.DB.Dialect)
	config := phoneapi.Config{Router: k.Router, DB: db, Dialect: dialect, Name: k.Name, Country: EnvOr("PHONE_COUNTRY", "855")}
	bot, err := k.Bot()
	if err != nil {
		return nil, err
	}
	if bot != nil {
		config.Bot = bot
	}
	if token := EnvOr("TELEGRAM_GATEWAY_TOKEN", ""); token != "" {
		config.Senders = append(config.Senders, phoneapi.Gateway(token))
	}
	if token := EnvOr("WHATSAPP_TOKEN", ""); token != "" {
		config.Senders = append(config.Senders, phoneapi.WhatsApp(phoneapi.WhatsAppConfig{Token: token, PhoneID: EnvOr("WHATSAPP_PHONE_ID", ""), Template: EnvOr("WHATSAPP_TEMPLATE", ""), Lang: EnvOr("WHATSAPP_LANG", "")}))
	}
	if config.Bot == nil && len(config.Senders) == 0 {
		return nil, nil
	}
	k.phone = phoneapi.New(config)
	return k.phone, k.phone.Init()
}

// Bot [Public]: returns the one Telegram bot of the app for login and messages, nil without TELEGRAM_BOT_TOKEN; call it before Start.
func (k *Kit) Bot() (*telegramapi.Module, error) {
	token := EnvOr("TELEGRAM_BOT_TOKEN", "")
	if k.bot != nil || token == "" {
		return k.bot, nil
	}
	bot := telegramapi.New(telegramapi.Config{Token: token, DB: k.DB.DB, Dialect: string(k.DB.Dialect)})
	if err := bot.Init(); err != nil {
		return nil, err
	}
	k.bot = bot
	return bot, nil
}

// createAdmin [Private]: creates the first admin account from ADMIN_PASSWORD.
func (k *Kit) createAdmin(ctx context.Context, admins []string) error {
	password := os.Getenv("ADMIN_PASSWORD")
	if len(admins) == 0 || password == "" {
		return nil
	}
	_, err := k.Auth.Database.FindUserByEmail(ctx, strings.ToLower(admins[0]))
	if errors.Is(err, authapi.ErrUserNotFound) {
		_, err = k.Auth.AdminCreateUser(ctx, admins[0], "admin", password)
	}
	if err != nil {
		return fmt.Errorf("create the admin account: %w", err)
	}
	return nil
}

// storage [Private]: MinIO or S3 with S3_ENDPOINT, else a folder.
func (k *Kit) storage(ctx context.Context) (fileapi.Store, error) {
	if os.Getenv("S3_ENDPOINT") == "" {
		return fileapi.Disk{Dir: filepath.Join(k.DataDir, "uploads")}, nil
	}
	s3 := fileapi.S3FromEnv()
	if err := s3.Check(); err != nil {
		return nil, err
	}
	if os.Getenv("S3_CREATE_BUCKET") == "true" {
		if err := s3.CreateBucket(ctx); err != nil {
			return nil, fmt.Errorf("storage (run: make services): %w", err)
		}
	}
	return s3, nil
}

// offsite [Private]: the storage for copies of the backups from BACKUP_S3_*, nil = off.
func offsite() (backupapi.Store, error) {
	endpoint := EnvOr("BACKUP_S3_ENDPOINT", "")
	if endpoint == "" {
		return nil, nil
	}
	s3 := fileapi.S3{Endpoint: endpoint, Region: EnvOr("BACKUP_S3_REGION", ""), Bucket: EnvOr("BACKUP_S3_BUCKET", ""), AccessKey: EnvOr("BACKUP_S3_ACCESS_KEY", ""), SecretKey: EnvOr("BACKUP_S3_SECRET_KEY", "")}
	if err := s3.Check(); err != nil {
		return nil, fmt.Errorf("BACKUP_S3_*: %w", err)
	}
	if s3.Endpoint == EnvOr("S3_ENDPOINT", "") && s3.Bucket == EnvOr("S3_BUCKET", "") {
		return nil, errors.New("BACKUP_S3_* is the storage of the images, use another place")
	}
	return s3, nil
}

var botName = regexp.MustCompile(`^@?[A-Za-z][A-Za-z0-9_]{4,31}$`)

// fixBotName [Private]: asks Telegram for the username of the bot when TELEGRAM_BOT_USERNAME cannot be one, like "My shop"; without an answer there is no Telegram button.
func fixBotName(api string) {
	const setting = "TELEGRAM_BOT_USERNAME"
	name, token := EnvOr(setting, ""), EnvOr("TELEGRAM_BOT_TOKEN", "")
	if name == "" || token == "" || botName.MatchString(name) {
		return
	}
	real, err := telegramapi.New(telegramapi.Config{Token: token, API: api}).Name(context.Background())
	if err != nil {
		slog.Error(setting+" is not a username, no Telegram button", "error", err)
	} else {
		slog.Warn(setting+" is not a username, write the right one in .env", "username", real)
	}
	_ = os.Setenv(setting, real)
}

// newMail [Private]: creates the email sender; without SMTP_HOST emails only go to the log.
func newMail(public bool) (*mailapi.Module, error) {
	config := mailapi.ConfigFromEnv()
	if config.Host == "" {
		if public {
			return nil, errors.New("SMTP_HOST is required for a public https address: sign-up sends a confirm link")
		}
		config.Sender = mailapi.LogSender{}
	}
	mail := mailapi.New(config)
	return mail, mail.Init()
}

// authMail [Private]: sends the emails of auth-api.
type authMail struct{ mail *mailapi.Module }

// SendPasswordReset [Public]: sends the reset link.
func (m authMail) SendPasswordReset(ctx context.Context, msg authapi.PasswordResetMessage) error {
	return m.mail.Send(ctx, mailapi.Message{To: msg.Email, Subject: "Reset your password", Text: notify.ResetText(msg)})
}

// SendEmailConfirm [Public]: sends the confirm link.
func (m authMail) SendEmailConfirm(ctx context.Context, msg authapi.EmailConfirmMessage) error {
	return m.mail.Send(ctx, mailapi.Message{To: msg.Email, Subject: "Confirm your email", Text: notify.ConfirmText(msg)})
}
