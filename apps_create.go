package main

import (
	"encoding/base64"
	"os"
	"strings"
)

// appsCreateCmd creates an app from a git repository, a Dockerfile or a prebuilt image on one of
// the customer's app servers. The project and environment are found or created, so a first app
// needs no console steps.
func appsCreateCmd() *Command {
	return &Command{
		Name: "create", Aliases: []string{"new"}, Short: "Create an app from a git repository, a Dockerfile or an image", Args: "<name>", MinArgs: 1, MaxArgs: 1,
		Long: `Creates an app on one of your app servers. Give exactly one source:
  --repo URL --branch NAME   a public git repository (build pack: --build-pack)
  --image NAME[:TAG]         a prebuilt image such as ghcr.io/acme/web:1.4
  --dockerfile FILE          a Dockerfile read from disk
The app lives in a project (--project, default "My project", created if it does not exist)
in the production environment. --server may be left out when you have exactly one app
server. The app is not deployed unless you pass --deploy.`,
		Examples: []string{
			"hostwolf apps create shop --repo https://github.com/acme/shop --branch main --port 3000 --deploy",
			"hostwolf apps create web --image nginx:1.27 --port 80 --server my-server --deploy",
			"hostwolf apps create api --dockerfile ./Dockerfile --port 8080",
		},
		Flags: func(f *flagSet) {
			f.String("server", "", "App server (uuid, name or hostname; default: your only app server)")
			f.String("project", "My project", "Project name (created when it does not exist)")
			f.String("repo", "", "Public git repository URL")
			f.String("branch", "main", "Git branch (with --repo)")
			f.String("build-pack", "nixpacks", "Build pack with --repo: nixpacks, railpack, dockerfile, static or dockercompose")
			f.String("image", "", "Prebuilt image, optionally with :tag")
			f.String("dockerfile", "", "Path of a Dockerfile to build from")
			f.String("port", "", "Port the app listens on")
			f.String("domain", "", "Custom domain URL, e.g. https://shop.example.com (default: a generated address)")
			f.Bool("deploy", false, "Deploy right after creating the app")
		},
		Run: func(c *Ctx) error {
			repo, image, dockerfile := strings.TrimSpace(c.String("repo")), strings.TrimSpace(c.String("image")), strings.TrimSpace(c.String("dockerfile"))
			sources := 0
			for _, s := range []string{repo, image, dockerfile} {
				if s != "" {
					sources++
				}
			}
			if sources != 1 {
				return usagef("give exactly one of --repo, --image or --dockerfile")
			}
			port := strings.TrimSpace(c.String("port"))
			if (repo != "" || image != "") && port == "" {
				return usagef("--port is required (the port your app listens on)")
			}
			var dockerfileText string
			if dockerfile != "" {
				raw, err := os.ReadFile(dockerfile)
				if err != nil {
					return usagef("cannot read %s: %v", dockerfile, err)
				}
				dockerfileText = string(raw)
			}
			cl, err := c.apps()
			if err != nil {
				return err
			}
			srv, err := appsPickServer(cl, c.String("server"))
			if err != nil {
				return err
			}
			projectUUID, err := appsFindOrCreateProject(cl, c.String("project"))
			if err != nil {
				return err
			}
			body := map[string]any{
				"project_uuid": projectUUID, "server_uuid": firstNonEmpty(str(srv, "server_uuid"), str(srv, "uuid")), "environment_name": "production",
				"name": c.Arg(0), "instant_deploy": c.Bool("deploy"),
			}
			if port != "" {
				body["ports_exposes"] = port
			}
			if d := strings.TrimSpace(c.String("domain")); d != "" {
				body["domains"] = d
			}
			path := "/applications/public"
			switch {
			case repo != "":
				body["git_repository"], body["git_branch"], body["build_pack"] = repo, c.String("branch"), c.String("build-pack")
			case image != "":
				path = "/applications/dockerimage"
				name, tag := image, "latest"
				if i := strings.LastIndex(image, ":"); i > strings.LastIndex(image, "/") {
					name, tag = image[:i], image[i+1:]
				}
				body["docker_registry_image_name"], body["docker_registry_image_tag"] = name, tag
			default:
				path = "/applications/dockerfile"
				body["dockerfile"] = base64.StdEncoding.EncodeToString([]byte(dockerfileText))
			}
			r, err := cl.Do(Req{Method: "POST", Path: path, Body: body})
			if err != nil {
				return err
			}
			if c.JSON {
				return printJSON(c, r.Data)
			}
			c.Printf("App %s created on %s.\n", c.Arg(0), firstNonEmpty(str(srv, "name"), str(srv, "uuid")))
			if c.Bool("deploy") {
				c.Printf("Deploying now. Follow it with: hostwolf apps logs %s\n", c.Arg(0))
			} else {
				c.Printf("It is not deployed yet. Deploy it with: hostwolf apps deploy %s\n", c.Arg(0))
			}
			return nil
		},
	}
}

// appsPickServer resolves --server, or the team's only app server when the flag is empty.
func appsPickServer(cl *Client, ref string) (any, error) {
	if strings.TrimSpace(ref) != "" {
		return resolvePurchased(cl, ref)
	}
	all, err := cl.Get("/hostwolf/servers", nil)
	if err != nil {
		return nil, err
	}
	var apps []any
	for _, s := range list(all) {
		if str(s, "kind") == "app" || str(s, "kind") == "" {
			apps = append(apps, s)
		}
	}
	switch len(apps) {
	case 1:
		return apps[0], nil
	case 0:
		return nil, &ExitError{Code: exitNotFound, Msg: "Error: you have no app server yet. Buy one first: hostwolf apps servers purchase."}
	}
	return nil, usagef("you have %d app servers; choose one with --server", len(apps))
}

// appsFindOrCreateProject returns the uuid of the named project, creating it when missing.
func appsFindOrCreateProject(cl *Client, name string) (string, error) {
	name = strings.TrimSpace(name)
	all, err := cl.Get("/projects", nil)
	if err != nil {
		return "", err
	}
	for _, p := range list(all) {
		if strings.EqualFold(str(p, "name"), name) {
			return str(p, "uuid"), nil
		}
	}
	r, err := cl.Do(Req{Method: "POST", Path: "/projects", Body: map[string]any{"name": name}})
	if err != nil {
		return "", err
	}
	return str(r.Data, "uuid"), nil
}
