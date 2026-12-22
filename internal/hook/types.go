package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"text/template"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/browningluke/mangathr/v3/internal/config"
	"github.com/browningluke/mangathr/v3/internal/httpx"
)

func init() {
	Register("discord", newDiscord)
	Register("webhook", newWebhook)
	Register("exec", newExec)
}

// Hook endpoints aren't guaranteed idempotent, so there are no retries here.
var client = &http.Client{Timeout: 30 * time.Second}

func send(ctx context.Context, method, url string, body []byte, h http.Header) (int, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header = h
	req.Header.Set("User-Agent", httpx.UserAgent)
	res, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	res.Body.Close()
	return res.StatusCode, nil
}

// --- discord ---

type discord struct {
	url                          string
	embed                        bool
	color                        int
	title, desc, footer, message *template.Template
}

func newDiscord(n *yaml.Node) (Sender, error) {
	var c struct {
		Common     `yaml:",inline"`
		WebhookURL string `yaml:"webhookURL"`
		Embed      bool   `yaml:"embed"`
		Template   struct {
			Title, Description, Footer, Message string
			Color                               int
		} `yaml:"template"`
	}
	if err := config.Decode(n, &c); err != nil {
		return nil, err
	}
	if c.WebhookURL == "" {
		return nil, errors.New("webhookURL is required")
	}
	d := &discord{url: c.WebhookURL, embed: c.Embed, color: c.Template.Color}
	var err error
	for _, f := range []struct {
		dst  **template.Template
		name string
		src  string
	}{
		{&d.title, "template.title", c.Template.Title},
		{&d.desc, "template.description", c.Template.Description},
		{&d.footer, "template.footer", c.Template.Footer},
		{&d.message, "template.message", c.Template.Message},
	} {
		if *f.dst, err = Template(f.name, f.src); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func (d *discord) Send(ctx context.Context, data any) error {
	var errs []error
	render := func(t *template.Template) string {
		s, err := Render(t, data)
		errs = append(errs, err)
		return s
	}
	var payload any = map[string]string{"content": render(d.message)}
	if d.embed {
		embed := map[string]any{"title": render(d.title), "description": render(d.desc)}
		if d.color != 0 {
			embed["color"] = d.color
		}
		if f := render(d.footer); f != "" {
			embed["footer"] = map[string]string{"text": f}
		}
		payload = map[string]any{"embeds": []any{embed}}
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	code, err := send(ctx, http.MethodPost, d.url, b, http.Header{"Content-Type": {"application/json"}})
	if err == nil && code >= 300 {
		err = fmt.Errorf("HTTP %d", code)
	}
	return err
}

// --- webhook ---

type webhook struct {
	url, method string
	successCode int
	body        *template.Template
	headers     map[string]*template.Template
}

func newWebhook(n *yaml.Node) (Sender, error) {
	var c struct {
		Common      `yaml:",inline"`
		URL         string            `yaml:"url"`
		Method      string            `yaml:"method"`
		SuccessCode int               `yaml:"successCode"`
		Body        string            `yaml:"body"`
		Headers     map[string]string `yaml:"headers"`
	}
	c.Method = "POST"
	if err := config.Decode(n, &c); err != nil {
		return nil, err
	}
	c.Method = strings.ToUpper(c.Method)
	switch {
	case c.URL == "":
		return nil, errors.New("url is required")
	case !strings.Contains(" GET POST PUT PATCH ", " "+c.Method+" "):
		return nil, fmt.Errorf("method: %q is not one of GET, POST, PUT, PATCH", c.Method)
	}
	w := &webhook{url: c.URL, method: c.Method, successCode: c.SuccessCode, headers: map[string]*template.Template{}}
	var err error
	if w.body, err = Template("body", c.Body); err != nil {
		return nil, err
	}
	for k, v := range c.Headers {
		if w.headers[k], err = Template("headers."+k, v); err != nil {
			return nil, err
		}
	}
	return w, nil
}

func (w *webhook) Send(ctx context.Context, data any) error {
	body, err := Render(w.body, data)
	if err != nil {
		return err
	}
	h := http.Header{"Content-Type": {"application/json"}}
	for k, t := range w.headers {
		v, err := Render(t, data)
		if err != nil {
			return err
		}
		h.Set(k, v)
	}
	code, err := send(ctx, w.method, w.url, []byte(body), h)
	switch {
	case err != nil:
		return err
	case w.successCode != 0 && code != w.successCode:
		return fmt.Errorf("HTTP %d, want %d", code, w.successCode)
	case w.successCode == 0 && code >= 300:
		return fmt.Errorf("HTTP %d", code)
	}
	return nil
}

// --- exec ---

type execHook struct {
	command string
	args    []*template.Template
	env     map[string]*template.Template
}

func newExec(n *yaml.Node) (Sender, error) {
	var c struct {
		Common  `yaml:",inline"`
		Command string            `yaml:"command"`
		Args    []string          `yaml:"args"`
		Env     map[string]string `yaml:"env"`
	}
	if err := config.Decode(n, &c); err != nil {
		return nil, err
	}
	if c.Command == "" {
		return nil, errors.New("command is required")
	}
	e := &execHook{command: c.Command, env: map[string]*template.Template{}}
	for i, a := range c.Args {
		t, err := Template(fmt.Sprintf("args[%d]", i), a)
		if err != nil {
			return nil, err
		}
		e.args = append(e.args, t)
	}
	for k, v := range c.Env {
		t, err := Template("env."+k, v)
		if err != nil {
			return nil, err
		}
		e.env[k] = t
	}
	return e, nil
}

func (e *execHook) Send(ctx context.Context, data any) error {
	args := make([]string, len(e.args))
	for i, t := range e.args {
		var err error
		if args[i], err = Render(t, data); err != nil {
			return err
		}
	}
	cmd := exec.CommandContext(ctx, e.command, args...)
	cmd.Env = os.Environ()
	for k, t := range e.env {
		v, err := Render(t, data)
		if err != nil {
			return err
		}
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", e.command, err, bytes.TrimSpace(out))
	}
	return nil
}
