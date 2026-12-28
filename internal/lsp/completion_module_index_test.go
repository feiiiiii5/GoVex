package lsp

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func moduleCompletionProject(t testing.TB) (string, func() []completionItem) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "ui")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "_mod.gox"), []byte(`map { ui -> "./ui/" }`), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(bytes.NewBuffer(nil), io.Discard)
	uri := pathToFileURI(filepath.Join(root, "App.gox"))
	line := `from "ui" use `
	srv.docs[uri] = "mod app\n" + line + "\n"
	return dir, func() []completionItem { return srv.complete(uri, 1, len(line)) }
}

func writeModuleFixture(t testing.TB, dir, name, source string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestModuleCompletionDirectoryChanges(t *testing.T) {
	dir, complete := moduleCompletionProject(t)
	writeModuleFixture(t, dir, "a-private.gox", "mod alpha\ncomponent Private() { return <div /> }\n")
	writeModuleFixture(t, dir, "b-routes.gox", "mod zeta\nexport routes Routes { \"/\" -> Home }\n")
	writeModuleFixture(t, dir, "c-export.gox", "mod alpha\nexport component Header() { return <div /> }\n")
	writeModuleFixture(t, dir, "d-duplicate.gox", "mod zeta\nexport component Footer() { return <div /> }\n")
	writeModuleFixture(t, dir, "e-private.gox", "mod hidden\ncomponent Private() { return <div /> }\n")
	writeModuleFixture(t, dir, "f-invalid.gox", "mod broken\nexport component")
	writeModuleFixture(t, dir, "style.css", "body {}")
	assertModules := func(want ...string) {
		t.Helper()
		items := complete()
		var got []string
		for _, item := range items {
			if item.Kind == 9 {
				got = append(got, item.Label)
				if item.Detail != fmt.Sprintf("GoX module (mod %s)", item.Label) {
					t.Fatalf("unexpected module detail: %+v", item)
				}
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("module completions: got %v, want %v (all: %+v)", got, want, items)
		}
		if len(items) != len(want)+2 || items[len(want)].Label != "{ ... }" || items[len(want)+1].Label != `"style.css"` {
			t.Fatalf("component/CSS completions missing or duplicated: %+v", items)
		}
	}
	assertModules("zeta", "alpha")
	assertModules("zeta", "alpha")

	writeModuleFixture(t, dir, "c-export.gox", "mod beta\nexport component Header() { return <div /> }\n")
	changed := time.Now().Add(time.Second)
	if err := os.Chtimes(filepath.Join(dir, "c-export.gox"), changed, changed); err != nil {
		t.Fatal(err)
	}
	assertModules("zeta", "beta")
	writeModuleFixture(t, dir, "a-new.gox", "mod omega\nexport component New() { return <div /> }\n")
	assertModules("omega", "zeta", "beta")
	if err := os.Remove(filepath.Join(dir, "d-duplicate.gox")); err != nil {
		t.Fatal(err)
	}
	assertModules("omega", "zeta", "beta")
	if err := os.Remove(filepath.Join(dir, "b-routes.gox")); err != nil {
		t.Fatal(err)
	}
	assertModules("omega", "beta")

	// A rewrite can preserve the timestamp while changing the file size.
	writeModuleFixture(t, dir, "c-export.gox", "mod longername\nexport component Header() { return <div /> }\n")
	if err := os.Chtimes(filepath.Join(dir, "c-export.gox"), changed, changed); err != nil {
		t.Fatal(err)
	}
	assertModules("omega", "longername")
}

func TestModuleCompletionFollowsSymlinkTarget(t *testing.T) {
	dir, complete := moduleCompletionProject(t)
	target := filepath.Join(t.TempDir(), "target.gox")
	if err := os.WriteFile(target, []byte("mod original\nexport component Card() { return <div /> }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "linked.gox")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if items := complete(); len(items) != 2 || items[0].Label != "original" {
		t.Fatalf("expected original linked module, got %+v", items)
	}
	if err := os.WriteFile(target, []byte("mod replaced\nexport component Card() { return <div /> }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed := time.Now().Add(time.Second)
	if err := os.Chtimes(target, changed, changed); err != nil {
		t.Fatal(err)
	}
	if items := complete(); len(items) != 2 || items[0].Label != "replaced" {
		t.Fatalf("expected refreshed linked module, got %+v", items)
	}
}

func TestModuleCompletionRespectsPackageExports(t *testing.T) {
	dir, complete := moduleCompletionProject(t)
	writeModuleFixture(t, dir, "_mod.gox", "pkg { name -> \"example\" entry -> \"./entry.gox\" }")
	writeModuleFixture(t, dir, "entry.gox", "mod entry\ncomponent Private() { return <div /> }\n")
	writeModuleFixture(t, dir, "other.gox", "mod other\nexport component Public() { return <div /> }\n")
	items := complete()
	if len(items) != 1 || items[0].Label != "other" {
		t.Fatalf("package entry has no exported components: %+v", items)
	}
	writeModuleFixture(t, dir, "entry.gox", "mod entry\nexport component PublicEntry() { return <div /> }\n")
	items = complete()
	if len(items) != 3 || items[0].Label != "entry" || items[1].Label != "other" || items[2].Label != "{ ... }" {
		t.Fatalf("expected both module choices and the package entry export choice: %+v", items)
	}
}

func BenchmarkModuleCompletionWarmDirectory(b *testing.B) {
	dir, complete := moduleCompletionProject(b)
	for i := 0; i < 200; i++ {
		writeModuleFixture(b, dir, fmt.Sprintf("%04d.gox", i), fmt.Sprintf("mod module%d\nexport component Card%d() { return <div /> }\n", i, i))
	}
	if items := complete(); len(items) != 201 {
		b.Fatalf("expected 200 modules and the component choice, got %d", len(items))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if items := complete(); len(items) != 201 {
			b.Fatalf("unexpected completion count: %d", len(items))
		}
	}
}

func TestModuleCompletionAtomicReplacementWithSameStamp(t *testing.T) {
	dir, complete := moduleCompletionProject(t)
	name := filepath.Join(dir, "module.gox")
	writeModuleFixture(t, dir, "module.gox", "mod alpha\nexport component Card() { return <div /> }\n")
	file, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	before, err := file.Stat()
	if closeErr := file.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if items := complete(); len(items) != 2 || items[0].Label != "alpha" {
		t.Fatalf("expected initial module, got %+v", items)
	}
	replacement := filepath.Join(dir, "replacement.tmp")
	writeModuleFixture(t, dir, "replacement.tmp", "mod omega\nexport component Card() { return <div /> }\n")
	if err := os.Chmod(replacement, before.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, name); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(before, after) || before.Size() != after.Size() || before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("replacement did not reproduce the same-stamp different-file fixture: before %v, after %v", before, after)
	}
	if items := complete(); len(items) != 2 || items[0].Label != "omega" {
		t.Fatalf("expected atomically replaced module, got %+v", items)
	}
}
