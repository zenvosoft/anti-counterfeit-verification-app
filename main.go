// Command anti-counterfeit-verification-app lets buyers check the code on a
// product, and shows the brand where codes are copied.
package main

import (
	"log"
	"os"

	"zenvosoft.com/anti-counterfeit-verification-app/internal/domain"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/handlers"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/auth"
	"zenvosoft.com/anti-counterfeit-verification-app/internal/platform/web"
	"zenvosoft.com/anti-counterfeit-verification-app/ui"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	app, err := web.New(web.Config{
		Name:      "Product Check",
		Tagline:   "Type the code from the label. We tell you what we know about it, and what we cannot know.",
		Accent:    "#1d4ed8",
		Port:      8124,
		RoleNames: map[string]string{auth.Operator: "Brand protection", auth.Supervisor: "Product manager"},
		Nav: []web.NavItem{
			{Label: "Dashboard", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Cases", Path: "/cases", Role: auth.Viewer},
			{Label: "Checks", Path: "/checks", Role: auth.Viewer},
			{Label: "Look up a code", Path: "/unit", Role: auth.Viewer},
			{Label: "Batches and codes", Path: "/batches", Role: auth.Viewer},
			{Label: "Products", Path: "/products", Role: auth.Viewer},
			{Label: "Statistics", Path: "/stats", Role: auth.Viewer},
			{Label: "Page for buyers", Path: "/check", Role: auth.Viewer},
			{Label: "Limits and texts", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		return err
	}
	svc := domain.New(app.DB, app.Audit)
	app.OnStart(svc.Start)
	handlers.Register(app, svc, os.Getenv("TRUST_PROXY") == "true")
	return app.Run()
}
