# app-kit: The start of every app template

**[Example](https://sornisith.github.io/example/app-kit)**

Connects database, login, roles, email, jobs, image storage, limits, error alerts and the daily backup. The settings come from `.env`. The app templates use it, your app has only its own code.

## Configuration

```go
type app struct{ *appkit.Kit }

func newApp() (*app, error) {
	kit, err := appkit.New(appkit.Config{Name: "My app", Welcome: "/"})
	if err != nil {
		return nil, err
	}
	kit.Router.GET("/hello", kit.Auth.RequireAuth(), hello)
	return &app{kit}, kit.Start(nil)
}

func main() { appkit.Main(newApp) }
```

### Config

| Field | Type | Default |
| --- | --- | --- |
| `Name` | `string` | `"My app"`; `APP_NAME` wins |
| `Welcome` | `string` | page after the login |
| `Roles` | `[]authperm.Role` | more roles than `authperm.StandardRoles()` |
| `Scripts` | `[]string` | none; `"https://example.com"` = scripts of this website may run too. Only script files run, no `<script>` with code inside the HTML |
| `NoSignUp` | `bool` | `false`; `true` = no `/register`, you add accounts on `/admin/roles` |
| `Monitor` | `bool` | `false`; `true` = errors and slow pages on `/admin/monitor`, for the people of `/admin/roles`; pages after the login pages are measured |
| `Uploads` | `[]string` | `"/api/files"`, routes for big files |
| `Settings` | `[]byte` | none; the file `app.config`, from `go:embed` |
| `Hide` | `[]string` | none; secret paths, not in the log |
| `OnDelete` | `func(ctx, authapi.User) error` | none; delete the data of a user |
| `OnLogin` | `func(*gin.Context, authapi.User)` | none |
| `LoginHeader` | `func(c *gin.Context) template.HTML` | none; the navigation of your app on the login pages |
| `BeforeLogin` | `func(*Kit) error` | none; middleware for all pages, like `themeui`; only `Router` and `DB` are ready |
| `BeforeRoutes` | `func(*Kit) error` | none; middleware for all routes after the login pages |

## Custom

```go
func (a *app) Seed(ctx context.Context) error { return addExamples(ctx, a.DB.DB) } // go run . seed
func (a *app) Command(ctx context.Context, args []string) error { return a.importOld(ctx, args) } // go run . import old.csv

files := fileapi.New(fileapi.Config{Router: kit.Router, Auth: kit.Auth, DB: kit.DB.DB, Dialect: string(kit.DB.Dialect), Store: kit.Store})
err = files.Init()
err = kit.Start(files) // the images go into the daily backup; kit.Start(files, ids) also files of other modules
```

## API

- `appkit.Main(newApp)`: `.env`, server, clean stop, `seed`, your own commands with `Command`
- `appkit.New(config Config) (*Kit, error)`, `(k *Kit) Start(files *fileapi.Module, more ...func(ctx context.Context) ([]string, error)) error`, `Handler() http.Handler`, `Close(ctx) error`
- `(k *Kit) Bot() (*telegramapi.Module, error)`: the one Telegram bot of the app, `nil` without `TELEGRAM_BOT_TOKEN`; call it before `Start`
- `(k *Kit) Phone() (*phoneapi.Module, error)`: codes for phone numbers, `nil` without a bot or token; call it before `Start`
- `kit.Settings.Read("file-ui", &config)`: values of `app.config`, before `fileui.New(config)`; the page is `/settings-dev`, see `settings-api`
- On your computer (`PUBLIC_BASE_URL` with `localhost`): button with a bug icon at the bottom right of every page with your developer pages, see `dev-ui`
- Texts go out with gzip and an `ETag`; a page that did not change is not sent again
- `go run . settings`: every setting for `app.config`: name, value now, explanation; starts with empty test data
- `go run . check`: starts the app once with empty test data, says what is wrong in `app.config` and missing in `.env`
- `appkit.Kit`: `Name`, `DataDir`, `URL`, `Key`, `OldKeys`, `Router`, `DB`, `Auth`, `Perms`, `Guard`, `Jobs`, `Mail`, `Settings`, `Store`
- `appkit.EnvOr(name, fallback) string`, `EnvList(name) []string`, `LoadEnv(path) error`, `Alerts(handler, send) slog.Handler`

## Environment

| Variable | Purpose | Default |
| --- | --- | --- |
| `SESSION_KEY` | 32+ random characters | required |
| `APP_NAME` `LISTEN` `DATA_DIR` `THEME` | name, address, folder, login pages | `Config.Name`, `127.0.0.1:8080`, `./data`, `light` |
| `PUBLIC_BASE_URL` | address of the app; `127.0.0.1` goes to `localhost` when it is set so, and back | required online |
| `DATABASE_URL` | PostgreSQL or MySQL | SQLite in `DATA_DIR` |
| `S3_*` | image storage | folder in `DATA_DIR` |
| `ADMIN_EMAILS` `ADMIN_PASSWORD` | owner account | none |
| `SMTP_*` / `ALERT_EMAIL` | email server / gets app errors | log only / off |
| `BACKUP_DIR` | daily copy of database and images, newest 7 | `backups` in `DATA_DIR` with SQLite, else off |
| `BACKUP_S3_ENDPOINT` `BACKUP_S3_REGION` `BACKUP_S3_BUCKET` `BACKUP_S3_ACCESS_KEY` `BACKUP_S3_SECRET_KEY` | every hour: new backups, encrypted, also to this storage; take another company than your server | off |
| `BACKUP_PASSWORD` | encrypts them, 20+ characters: `openssl rand -hex 24`; keep it in a password manager | required with `BACKUP_S3_*` |
| `PHONE_LOGIN` `PHONE_COUNTRY` | `true` = login by phone number / country code | off / `855` |
| `TELEGRAM_BOT_TOKEN` | free login by phone, see `phone-api` | off |
| `TELEGRAM_BOT_USERNAME` | with the token: Telegram login button, `my_shop_bot`; a name that cannot be right is looked up at Telegram | off |
| `TELEGRAM_GATEWAY_TOKEN` `WHATSAPP_TOKEN` `WHATSAPP_PHONE_ID` `WHATSAPP_TEMPLATE` `WHATSAPP_LANG` | paid codes | off |
| `HUMAN_CHECK` | the browser solves a small task before sign-up | `true` with `https` |
| `SHARED_LIMITS` | `true` = request limits and blocks count on all servers together, for an app on more than one server | off |
| `TRUSTED_PROXIES` | addresses of your proxy | none |

## Limits

- Call `Start` last, after your own `Jobs.Handle` and `Jobs.Every`.
- Login: 30 tries a minute from one address, on all servers together. The general limit counts on each server alone.
- Test a restore of the backup before you need it.
