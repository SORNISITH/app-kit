package appkit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	dbconnector "github.com/SORNISITH/db-connector"
	settingsapi "github.com/SORNISITH/settings-api"
	"github.com/gin-gonic/gin"
)

// neededOnline [Private]: names in .env that an app on the internet needs.
var neededOnline = [][2]string{
	{"DOMAIN", "shop.example.com"},
	{"ADMIN_EMAILS", "your own email"},
	{"SMTP_HOST", "the server that sends your emails"},
	{"SMTP_FROM", "My app <app@example.com>"},
}

var placeholder = regexp.MustCompile(`^@[A-Z0-9_]+@$`)

// outside [Private]: names in .env that reach real data or real people; the check runs without them.
var outside = []string{
	"DATABASE_URL", "DB_DSN", "DB_DIALECT", "DB_DRIVER", "S3_ENDPOINT", "BACKUP_DIR", "BACKUP_S3_ENDPOINT",
	"ALERT_EMAIL", "TELEGRAM_BOT_TOKEN", "TELEGRAM_BOT_USERNAME", "PHONE_LOGIN",
}

// check [Private]: starts the app once with empty test data, and says what is wrong or missing.
func check[A App](open func() (A, error)) error {
	if err := databaseAnswers(); err != nil {
		return err
	}
	missing := missingOnline()
	if err := try(open, func(A) error { return nil }); err != nil {
		return err
	}
	fmt.Println("ok: the app starts, app.config is right")
	if len(missing) > 0 {
		return errors.New("before you go online, set in .env:\n  " + strings.Join(missing, "\n  "))
	}
	fmt.Println("ok: .env is ready to go online")
	return nil
}

// try [Private]: starts the app with empty test data, uses it and closes it.
func try[A App](open func() (A, error), use func(app A) error) error {
	dir, err := os.MkdirTemp("", "check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	for _, name := range outside {
		os.Setenv(name, "")
	}
	os.Setenv("DATA_DIR", dir)
	gin.DefaultWriter = io.Discard // no list of routes
	app, err := open()
	if err != nil {
		return fmt.Errorf("the app does not start: %w", err)
	}
	return errors.Join(use(app), app.Close(context.Background()))
}

// printSettings [Private]: writes every setting that app.config can change.
func printSettings[A App](open func() (A, error), w io.Writer) error {
	return try(open, func(app A) error {
		kit, ok := any(app).(interface{ settings() *settingsapi.Module })
		if !ok {
			return errors.New("the app has no *appkit.Kit inside")
		}
		return kit.settings().Print(w)
	})
}

// settings [Private]: finds the settings in an app with an embedded *Kit.
func (k *Kit) settings() *settingsapi.Module { return k.Settings }

// databaseAnswers [Private]: connects to the real database and changes nothing; a SQLite file needs no check.
func databaseAnswers() error {
	config := dbconnector.ConfigFromEnv()
	if config.Dialect == dbconnector.SQLite {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := dbconnector.Open(ctx, config)
	if err != nil {
		return fmt.Errorf("the database does not answer, look at DATABASE_URL in .env: %w", err)
	}
	fmt.Println("ok: the database answers")
	return db.Close()
}

// missingOnline [Private]: lines like "DOMAIN: shop.example.com" for all that is empty or still the example.
func missingOnline() (missing []string) {
	for _, need := range neededOnline {
		value := os.Getenv(need[0])
		if value == "" || need[0] == "ADMIN_EMAILS" && strings.HasSuffix(value, "@example.com") {
			missing = append(missing, need[0]+": "+need[1])
		}
	}
	for _, line := range os.Environ() {
		if name, value, _ := strings.Cut(line, "="); placeholder.MatchString(value) {
			missing = append(missing, name+": still has "+value)
		}
	}
	return missing
}
