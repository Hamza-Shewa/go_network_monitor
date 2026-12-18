package window

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
)

//go:embed page/index.html page/style.css page/logic.js page/bridge.js page/chart.js page/app.js
//go:embed page/uplot/uPlot.iife.min.js page/uplot/uPlot.min.css page/uplot/LICENSE
var pageFiles embed.FS

var (
	tabs    = []string{"graph", "apps", "alerts", "system"}
	styles  = []string{"uplot/uPlot.min.css", "style.css"}
	scripts = []string{"uplot/uPlot.iife.min.js", "logic.js", "bridge.js", "chart.js", "app.js"}
)

// Page returns the whole page as one document, because a window without a web
// server has nowhere to load other files from.
func Page(startTab string) (string, error) {
	return buildPage(startTab, "", "")
}

// PreviewPage is the page for a normal browser. transport is a script that
// stands in for the window, and it may call the server the page came from.
func PreviewPage(startTab, transport string) (string, error) {
	return buildPage(startTab, transport, " connect-src 'self';")
}

func buildPage(startTab, transport, extraPolicy string) (string, error) {
	if startTab == "" {
		startTab = tabs[0]
	}
	if !slices.Contains(tabs, startTab) {
		return "", fmt.Errorf("unknown tab %q", startTab)
	}

	var styleTags, scriptTags, styleHashes, scriptHashes strings.Builder
	for _, name := range styles {
		text, err := readPageFile(name)
		if err != nil {
			return "", err
		}
		styleTags.WriteString("<style>" + text + "</style>\n")
		styleHashes.WriteString(" " + policyHash(text))
	}
	addScript := func(text string) {
		scriptTags.WriteString("<script>" + text + "</script>\n")
		scriptHashes.WriteString(" " + policyHash(text))
	}
	if transport != "" {
		addScript(transport)
	}
	for _, name := range scripts {
		text, err := readPageFile(name)
		if err != nil {
			return "", err
		}
		addScript(text)
	}

	// Only the exact scripts and styles above may run, and nothing may be loaded.
	// Trusted types also make the browser refuse innerHTML, which matters because
	// any program can choose the name and path we show.
	policy := "default-src 'none'; script-src" + scriptHashes.String() + "; style-src" + styleHashes.String() +
		";" + extraPolicy + " base-uri 'none'; form-action 'none'; require-trusted-types-for 'script'"

	html, err := readPageFile("index.html")
	if err != nil {
		return "", err
	}
	return strings.NewReplacer(
		"{{policy}}", policy,
		"{{tab}}", startTab,
		"{{styles}}", styleTags.String(),
		"{{scripts}}", scriptTags.String(),
	).Replace(html), nil
}

// readPageFile returns an embedded file with plain line ends. A browser reads
// CRLF as LF before it compares a script with its hash, and git may have
// checked the file out with CRLF.
func readPageFile(name string) (string, error) {
	data, err := pageFiles.ReadFile("page/" + name)
	if err != nil {
		return "", fmt.Errorf("read page file: %w", err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n"), nil
}

func policyHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}
