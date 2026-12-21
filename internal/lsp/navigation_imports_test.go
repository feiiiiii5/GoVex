package lsp

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func BenchmarkRepeatedGoXNavigation(b *testing.B) {
	dir := b.TempDir()
	ui := filepath.Join(dir, "ui")
	if err := os.Mkdir(ui, 0o755); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "_mod.gox"), []byte(`map { ui -> "./ui/" }`), 0o644); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ui, "Header.gox"), []byte("mod ui\nexport component Header() { return <h1 /> }\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	var doc strings.Builder
	doc.WriteString("mod app\nfrom \"ui\" use { Header }\n")
	for i := 0; i < 160; i++ {
		fmt.Fprintf(&doc, "export component Block%d() { return <div><Header /></div> }\n", i)
	}
	uri := pathToFileURI(filepath.Join(dir, "App.gox"))
	srv := NewServer(strings.NewReader(""), io.Discard)
	srv.gopls = nil
	srv.docs[uri] = doc.String()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if srv.definition(uri, 1, 17) == nil {
			b.Fatal("Header definition not found")
		}
		if srv.hover(uri, 1, 17) == nil {
			b.Fatal("Header hover not found")
		}
	}
}

func TestNavigationImportsTrackDocumentEditsAndClose(t *testing.T) {
	uri := pathToFileURI(filepath.Join(t.TempDir(), "App.gox"))
	const before = "mod app\nfrom \"ui\" use { Header }\n"
	const after = "mod app\nfrom \"icons\" use { Icon }\nexport component App() {"
	srv := NewServer(strings.NewReader(""), io.Discard)
	srv.gopls = nil
	srv.docs[uri] = before

	for i := 0; i < 2; i++ {
		if got := srv.navigationImports(uri, before); len(got) != 1 || got[0].From != "ui" {
			t.Fatalf("initial imports = %v", got)
		}
	}
	srv.handleMessage(rpcMessage{Method: "textDocument/didChange", Params: []byte(fmt.Sprintf(
		`{"textDocument":{"uri":%q},"contentChanges":[{"text":%q}]}`, uri, after,
	))})
	if _, cached := srv.navImports[uri]; cached {
		t.Fatal("edited document still has old cached imports")
	}
	if got := srv.navigationImports(uri, after); len(got) != 1 || got[0].From != "icons" {
		t.Fatalf("imports after incomplete edit = %v", got)
	}
	srv.handleMessage(rpcMessage{Method: "textDocument/didClose", Params: []byte(fmt.Sprintf(`{"textDocument":{"uri":%q}}`, uri))})
	if _, cached := srv.navImports[uri]; cached {
		t.Fatal("closed document still has cached imports")
	}
	_ = srv.navigationImports(uri, after)
	if _, cached := srv.navImports[uri]; cached {
		t.Fatal("navigation cached a closed document")
	}
}
