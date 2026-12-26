package views

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"

	"github.com/justinas/nosurf"
	"github.com/skaldfm/skald/internal/auth"
	"github.com/yuin/goldmark"
)

var (
	templates    map[string]*template.Template
	mu           sync.RWMutex
	logoPathFunc func() string
)

// SetLogoPathFunc sets the function used to resolve the current site logo path.
func SetLogoPathFunc(fn func() string) {
	logoPathFunc = fn
}

type nonceCtxKey struct{}

// WithNonce stores the per-request CSP nonce in the context so templates can
// stamp it onto inline <script> tags (`nonce="{{.Nonce}}"`). Set by the CSP
// middleware, which also emits the matching `script-src 'nonce-…'` header.
func WithNonce(ctx context.Context, nonce string) context.Context {
	return context.WithValue(ctx, nonceCtxKey{}, nonce)
}

func nonceFromContext(ctx context.Context) string {
	n, _ := ctx.Value(nonceCtxKey{}).(string)
	return n
}

// ShowColorPalette is the ordered list of available show color keys.
var ShowColorPalette = []string{"slate", "red", "orange", "yellow", "green", "blue", "purple", "pink"}

// ShowColor returns Tailwind classes for an episode card background tinted by show color.
func ShowColor(key string) string {
	if key == "" {
		key = "slate"
	}
	colors := map[string]string{
		"slate":  "bg-slate-100 dark:bg-slate-800/60",
		"red":    "bg-red-100 dark:bg-red-900/30",
		"orange": "bg-orange-100 dark:bg-orange-900/30",
		"yellow": "bg-yellow-100 dark:bg-yellow-900/30",
		"green":  "bg-green-100 dark:bg-green-900/30",
		"blue":   "bg-blue-100 dark:bg-blue-900/30",
		"purple": "bg-purple-100 dark:bg-purple-900/30",
		"pink":   "bg-pink-100 dark:bg-pink-900/30",
	}
	if c, ok := colors[key]; ok {
		return c
	}
	return colors["slate"]
}

// ShowColorDot returns a solid Tailwind bg class for a color swatch dot.
func ShowColorDot(key string) string {
	if key == "" {
		key = "slate"
	}
	dots := map[string]string{
		"slate":  "bg-slate-400",
		"red":    "bg-red-400",
		"orange": "bg-orange-400",
		"yellow": "bg-yellow-400",
		"green":  "bg-green-400",
		"blue":   "bg-blue-400",
		"purple": "bg-purple-400",
		"pink":   "bg-pink-400",
	}
	if c, ok := dots[key]; ok {
		return c
	}
	return dots["slate"]
}

// FuncMap returns the shared template function map.
func FuncMap() template.FuncMap {
	return template.FuncMap{
		"statusLabel":      StatusLabel,
		"statusColor":      StatusColor,
		"statusBarColor":   StatusBarColor,
		"showColor":        ShowColor,
		"showColorDot":     ShowColorDot,
		"showColorPalette": func() []string { return ShowColorPalette },
		"formatBytes":      formatBytes,
		"episodeCode":      EpisodeCode,
		"renderMarkdown":   renderMarkdown,
		"formatCurrency":   formatCurrency,
		"formatFloat":      formatFloat,
		"contains":         containsInt64,
		"toJSON":           toJSON,
		"picker":           picker,
		"hasPrefix":        strings.HasPrefix,
		"initial":          initial,
	}
}

// picker bundles the arguments of the tag-picker component: the form field name,
// the items to choose from and the IDs already chosen.
func picker(name string, items any, selected []int64) map[string]any {
	return map[string]any{"Name": name, "Items": items, "Selected": selected}
}

// initial returns the first character of s as an uppercase string, decoding by
// rune so multi-byte names ("Östen") don't get sliced mid-codepoint into mojibake.
func initial(s string) string {
	for _, r := range s {
		return strings.ToUpper(string(r))
	}
	return ""
}

func StatusLabel(s string) string {
	labels := map[string]string{
		"idea":      "Idea",
		"research":  "Research",
		"scripted":  "Scripted",
		"recorded":  "Recorded",
		"edited":    "Edited",
		"published": "Published",
	}
	if l, ok := labels[s]; ok {
		return l
	}
	return s
}

func StatusColor(s string) string {
	colors := map[string]string{
		"idea":      "bg-gray-100 text-gray-800 dark:bg-gray-700 dark:text-gray-300",
		"research":  "bg-blue-100 text-blue-800 dark:bg-blue-900/30 dark:text-blue-300",
		"scripted":  "bg-yellow-100 text-yellow-800 dark:bg-yellow-900/30 dark:text-yellow-300",
		"recorded":  "bg-purple-100 text-purple-800 dark:bg-purple-900/30 dark:text-purple-300",
		"edited":    "bg-orange-100 text-orange-800 dark:bg-orange-900/30 dark:text-orange-300",
		"published": "bg-green-100 text-green-800 dark:bg-green-900/30 dark:text-green-300",
	}
	if c, ok := colors[s]; ok {
		return c
	}
	return "bg-gray-100 text-gray-800 dark:bg-gray-700 dark:text-gray-300"
}

func StatusBarColor(s string) string {
	colors := map[string]string{
		"idea":      "bg-gray-300 dark:bg-gray-500",
		"research":  "bg-blue-400 dark:bg-blue-500",
		"scripted":  "bg-yellow-400 dark:bg-yellow-500",
		"recorded":  "bg-purple-400 dark:bg-purple-500",
		"edited":    "bg-orange-400 dark:bg-orange-500",
		"published": "bg-green-400 dark:bg-green-500",
	}
	if c, ok := colors[s]; ok {
		return c
	}
	return "bg-gray-300 dark:bg-gray-500"
}

func EpisodeCode(season, episode *int) string {
	if episode == nil {
		return ""
	}
	if season != nil {
		return fmt.Sprintf("S%02dE%02d", *season, *episode)
	}
	return fmt.Sprintf("E%02d", *episode)
}

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

func renderMarkdown(s string) template.HTML {
	var buf bytes.Buffer
	if err := goldmark.Convert([]byte(s), &buf); err != nil {
		return template.HTML(template.HTMLEscapeString(s))
	}
	return template.HTML(buf.String())
}

func formatCurrency(f *float64) string {
	if f == nil {
		return ""
	}
	return fmt.Sprintf("$%.2f", *f)
}

func formatFloat(f *float64) string {
	if f == nil {
		return ""
	}
	return fmt.Sprintf("%.2f", *f)
}

// toJSON returns a plain string so html/template applies contextual attribute
// escaping. Returning template.HTMLAttr here would emit unescaped output: a
// value containing a single quote (e.g. a guest named O'Brien) would break out
// of the surrounding single-quoted attribute, corrupting the JSON (silent data
// loss when the picker fails to parse) or injecting attributes (stored XSS).
// The browser decodes the escaped entities before JS reads dataset, so
// JSON.parse still receives valid JSON.
func toJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

func containsInt64(slice []int64, val int64) bool {
	for _, v := range slice {
		if v == val {
			return true
		}
	}
	return false
}

// Load parses all templates from the given filesystem (an embedded FS in release
// builds, or the on-disk templates directory during development).
func Load(fsys fs.FS) error {
	mu.Lock()
	defer mu.Unlock()

	templates = make(map[string]*template.Template)
	layout := "layouts/base.html"
	authLayout := "layouts/auth.html"
	components, _ := fs.Glob(fsys, "components/*.html")

	// Parse each page template with the layout and components
	pageDirs := []string{"shows", "episodes", "guests", "sponsorships", "prompter", "admin"}
	for _, dir := range pageDirs {
		pages, _ := fs.Glob(fsys, dir+"/*.html")
		for _, page := range pages {
			name := path.Base(page)
			files := append([]string{layout, page}, components...)
			t, err := template.New(path.Base(layout)).Funcs(FuncMap()).ParseFS(fsys, files...)
			if err != nil {
				return fmt.Errorf("parsing template %s: %w", name, err)
			}
			key := dir + "/" + name
			templates[key] = t
		}
	}

	// Parse auth templates with the auth layout
	authPages, _ := fs.Glob(fsys, "auth/*.html")
	for _, page := range authPages {
		name := path.Base(page)
		t, err := template.New(path.Base(authLayout)).Funcs(FuncMap()).ParseFS(fsys, authLayout, page)
		if err != nil {
			return fmt.Errorf("parsing auth template %s: %w", name, err)
		}
		templates["auth/"+name] = t
	}

	// Also parse standalone pages (like home)
	standalones, _ := fs.Glob(fsys, "*.html")
	for _, page := range standalones {
		name := path.Base(page)
		files := append([]string{layout, page}, components...)
		t, err := template.New(path.Base(layout)).Funcs(FuncMap()).ParseFS(fsys, files...)
		if err != nil {
			return fmt.Errorf("parsing template %s: %w", name, err)
		}
		templates[name] = t
	}

	return nil
}

// injectContext adds CurrentUser and CSRFToken to the template data map.
func injectContext(r *http.Request, data any) map[string]any {
	var m map[string]any
	if data == nil {
		m = make(map[string]any)
	} else if existing, ok := data.(map[string]any); ok {
		m = existing
	} else {
		// Data is a struct or something else — can't inject, return as-is wrapper
		m = map[string]any{"Data": data}
	}

	if r != nil {
		m["CSRFToken"] = nosurf.Token(r)
		m["CurrentUser"] = auth.UserFromContext(r.Context())
		m["RequestPath"] = r.URL.Path
		m["Nonce"] = nonceFromContext(r.Context())
	}

	// Inject logo path
	logoPath := "/static/images/logo.png"
	if logoPathFunc != nil {
		if p := logoPathFunc(); p != "" {
			logoPath = "/uploads/" + p
		}
	}
	m["LogoPath"] = logoPath

	return m
}

// Render executes a named template with the given data, auto-injecting
// CurrentUser and CSRFToken from the request context.
func Render(w io.Writer, r *http.Request, name string, data any) error {
	return render(w, r, name, "base", data)
}

// RenderAuth executes a named auth template with the auth layout.
func RenderAuth(w io.Writer, r *http.Request, name string, data any) error {
	return render(w, r, name, "auth", data)
}

// render executes the template into a buffer first, so a mid-render error
// leaves the ResponseWriter untouched (no half-written page, and the caller's
// error branch can still send a clean status) instead of a garbled response.
func render(w io.Writer, r *http.Request, name, layout string, data any) error {
	mu.RLock()
	t, ok := templates[name]
	mu.RUnlock()

	if !ok {
		return fmt.Errorf("template %q not found", name)
	}

	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, layout, injectContext(r, data)); err != nil {
		return err
	}
	_, err := buf.WriteTo(w)
	return err
}
