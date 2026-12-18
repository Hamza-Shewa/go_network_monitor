package window

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

func builtPage(t *testing.T) string {
	t.Helper()
	page, err := Page("apps")
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func TestPageAllowsOnlyItsOwnScriptsAndStyles(t *testing.T) {
	page := builtPage(t)
	found := regexp.MustCompile(`<meta http-equiv="Content-Security-Policy" content="([^"]*)">`).FindStringSubmatch(page)
	if found == nil {
		t.Fatal("the page has no Content-Security-Policy")
	}
	policy := found[1]
	for _, want := range []string{"default-src 'none'", "base-uri 'none'", "form-action 'none'", "require-trusted-types-for 'script'"} {
		if !strings.Contains(policy, want) {
			t.Errorf("policy %q lacks %q", policy, want)
		}
	}
	for _, bad := range []string{"unsafe", "*", "http", "data:", "connect-src", "'self'"} {
		if strings.Contains(policy, bad) {
			t.Errorf("policy %q contains %q", policy, bad)
		}
	}
	if strings.Index(page, found[0]) > strings.Index(page, "<style>") {
		t.Error("the policy must come before everything it covers")
	}

	for _, tag := range []string{"script", "style"} {
		blocks := regexp.MustCompile(`(?s)<`+tag+`>(.*?)</`+tag+`>`).FindAllStringSubmatch(page, -1)
		if want := strings.Count(page, "<"+tag); len(blocks) != want {
			t.Errorf("read %d %s blocks of %d; one of them contains a closing tag", len(blocks), tag, want)
		}
		for i, block := range blocks {
			if !strings.Contains(policy, policyHash(block[1])) {
				t.Errorf("%s block %d is not in the policy", tag, i)
			}
		}
	}
}

func TestPageHasTheStartTabAndNoPlaceholders(t *testing.T) {
	page := builtPage(t)
	if !strings.Contains(page, `data-tab="apps"`) {
		t.Error("the start tab is missing")
	}
	if strings.Contains(page, "{{") {
		t.Error("a placeholder was not filled in")
	}
	for _, file := range append(styles, scripts...) {
		text, err := readPageFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(page, text) {
			t.Errorf("%s is missing", file)
		}
	}
	if first, err := Page(""); err != nil || !strings.Contains(first, `data-tab="graph"`) {
		t.Errorf("an empty start tab should mean graph (%v)", err)
	}
	if _, err := Page(`"><script>`); err == nil {
		t.Error("an unknown tab was accepted")
	}
}

func TestPreviewPageOnlyAddsItsTransport(t *testing.T) {
	page, err := PreviewPage("graph", "let transport;")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page, policyHash("let transport;")) || !strings.Contains(page, "connect-src 'self'") {
		t.Error("the preview page cannot reach its server")
	}
}

// Nothing in our own files may point at the network, or set HTML from text.
func TestOwnFilesStayLocal(t *testing.T) {
	checked := 0
	err := fs.WalkDir(pageFiles, "page", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if strings.Contains(path, ".test.") {
			t.Errorf("%s is a test and should not be embedded", path)
		}
		if strings.Contains(path, "/uplot/") {
			return nil
		}
		checked++
		data, err := pageFiles.ReadFile(path)
		if err != nil {
			return err
		}
		// The SVG namespace is a name, not an address.
		text := strings.ReplaceAll(string(data), "http://www.w3.org/2000/svg", "")
		for _, bad := range []string{"http://", "https://", "url(", "@import", "innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval("} {
			if strings.Contains(text, bad) {
				t.Errorf("%s contains %q", path, bad)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked != 6 {
		t.Errorf("checked %d files, want 6", checked)
	}
}

func TestChartLibraryIsTheRecordedRelease(t *testing.T) {
	readme := readSource(t, "page/uplot/README.md")
	for _, name := range []string{"uPlot.iife.min.js", "uPlot.min.css", "LICENSE"} {
		text, err := readPageFile("uplot/" + name)
		if err != nil {
			t.Fatal(err)
		}
		line := fmt.Sprintf("| `%s` | `%x` |", name, sha256.Sum256([]byte(text)))
		if !strings.Contains(readme, line) {
			t.Errorf("README.md does not record %s", line)
		}
	}
}

// The window frame is drawn by Windows, so its colours are written twice.
func TestFrameHasThePageColour(t *testing.T) {
	css, err := readPageFile("style.css")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`--page: #([0-9a-f]{6});`).FindAllStringSubmatch(css, -1)
	if len(found) != 2 {
		t.Fatalf("found %d page colours, want a light and a dark one", len(found))
	}
	for i, c := range []frameColor{lightFrame, darkFrame} {
		if got := fmt.Sprintf("%02x%02x%02x", c.red, c.green, c.blue); got != found[i][1] {
			t.Errorf("frame is #%s, page is #%s", got, found[i][1])
		}
	}
}

// TestPageLogic runs the tests of logic.js, which need Node.
func TestPageLogic(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node is not installed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, node, "--test", "page/logic.test.js").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
