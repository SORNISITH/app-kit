// Demo of app-kit: go run ./example, then open http://localhost:8171
package main

import (
	"context"
	_ "embed"
	"html/template"
	"log"
	"net/http"
	"os"

	appkit "github.com/SORNISITH/app-kit"
	themeui "github.com/SORNISITH/theme-ui"
	"github.com/gin-gonic/gin"
)

//go:embed index.html
var pageText string

var page = template.Must(template.New("page").Parse(pageText))

// check [Private]: stops the demo on a setup error.
func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	dataDir, err := os.MkdirTemp("", "app-kit-example-")
	check(err)
	defer os.RemoveAll(dataDir)

	_ = os.Setenv("APP_NAME", "App Kit Demo")
	_ = os.Setenv("DB_DIALECT", "sqlite")
	_ = os.Setenv("DB_DSN", ":memory:")
	_ = os.Setenv("SESSION_KEY", "0123456789abcdef0123456789abcdef")
	_ = os.Setenv("PUBLIC_BASE_URL", "http://localhost:8171")
	_ = os.Setenv("ADMIN_EMAILS", "admin@example.com")
	_ = os.Setenv("ADMIN_PASSWORD", "demo-password-1234")
	_ = os.Setenv("DATA_DIR", dataDir)

	kit, err := appkit.New(appkit.Config{
		Name:    "App Kit Demo",
		Welcome: "/",
		Monitor: true,
		BeforeLogin: func(k *appkit.Kit) error {
			return themeui.New(themeui.Config{Router: k.Router, Pick: func(c *gin.Context) themeui.Theme {
				name, _ := c.Cookie("theme")
				theme, _ := themeui.Find(name)
				return theme
			}}).Init()
		},
	})
	check(err)
	defer func() { _ = kit.Close(context.Background()) }()

	kit.Router.GET("/demo.js", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/javascript; charset=utf-8", []byte(
			"document.getElementById('theme').addEventListener('change',function(){location='/?theme='+encodeURIComponent(this.value)})\n"+
				"for(const b of document.querySelectorAll('[data-open]'))b.addEventListener('click',function(){document.getElementById('view').src=this.dataset.open})\n",
		))
	})
	kit.Router.GET("/", func(c *gin.Context) {
		if name, set := c.GetQuery("theme"); set {
			if theme, ok := themeui.Find(name); ok {
				c.SetCookie("theme", theme.Name, 0, "/", "", false, true)
			} else {
				c.SetCookie("theme", "", -1, "/", "", false, true)
			}
			c.Redirect(http.StatusSeeOther, "/")
			return
		}
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		c.Header("Content-Type", "text/html; charset=utf-8")
		if err := page.Execute(c.Writer, gin.H{
			"Themes":  themeui.Themes,
			"Theme":   theme,
			"Name":    kit.Name,
			"Dialect": kit.DB.Dialect,
			"URL":     kit.URL,
		}); err != nil {
			log.Print(err)
		}
	})
	check(kit.Start(nil))
	check(kit.Router.Run("127.0.0.1:8171"))
}
