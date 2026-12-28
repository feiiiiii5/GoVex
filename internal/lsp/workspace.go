package lsp

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/govex-go/govex/internal/modfile"
	"github.com/govex-go/govex/internal/parser"
)

func moduleChoicesInDir(dir string) ([]completionItem, bool) {
	idx := getDirIndex(dir)
	var modules []completionItem
	if idx != nil {
		// The caller appends component and CSS completions.
		modules = append([]completionItem(nil), idx.modules...)
	}
	if pkgMF, ok := loadPackageMod(dir); ok {
		return modules, len(packageExportedComponents(pkgMF)) > 0
	}
	return modules, idx != nil && len(idx.items) > 0
}

func cssFilesInDir(dir string) []string {
	if pkgMF, ok := loadPackageMod(dir); ok {
		return packageExportedCSS(pkgMF)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil
	}
	if !info.IsDir() {
		if strings.HasSuffix(strings.ToLower(dir), ".css") {
			return []string{filepath.Base(dir)}
		}
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".css") {
			files = append(files, e.Name())
		}
	}
	sort.Strings(files)
	return files
}

type dirIndexStamp struct {
	mtime int64
	size  int64
	mode  os.FileMode
	info  os.FileInfo
}

func (s dirIndexStamp) matches(other dirIndexStamp) bool {
	return s.mtime == other.mtime && s.size == other.size && s.mode == other.mode && os.SameFile(s.info, other.info)
}

type dirIndexEntry struct {
	stamps  map[string]dirIndexStamp
	items   []completionItem
	modules []completionItem
	decls   map[string]*componentDecl
}

var (
	dirIndexMu    sync.RWMutex
	dirIndexCache = make(map[string]*dirIndexEntry)
)

func getDirIndex(dir string) *dirIndexEntry {
	cleanDir := filepath.Clean(dir)
	entries, err := os.ReadDir(cleanDir)
	if err != nil {
		return nil
	}
	stamps := make(map[string]dirIndexStamp, len(entries))
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".gox") || modfile.IsModFile(e.Name()) {
			continue
		}
		info, infoErr := e.Info()
		if infoErr == nil && info.Mode()&os.ModeSymlink != 0 {
			info, infoErr = os.Stat(filepath.Join(cleanDir, e.Name()))
		}
		if infoErr != nil || info.IsDir() {
			continue
		}
		stamps[e.Name()] = dirIndexStamp{info.ModTime().UnixNano(), info.Size(), info.Mode(), info}
		names = append(names, e.Name())
	}

	dirIndexMu.RLock()
	if cached, ok := dirIndexCache[cleanDir]; ok && len(cached.stamps) == len(stamps) {
		same := true
		for k, v := range stamps {
			if cv, exists := cached.stamps[k]; !exists || !cv.matches(v) {
				same = false
				break
			}
		}
		if same {
			dirIndexMu.RUnlock()
			return cached
		}
	}
	dirIndexMu.RUnlock()

	sort.Strings(names)
	var items, modules []completionItem
	decls := make(map[string]*componentDecl)
	seenModules := make(map[string]bool)
	cacheable := true
	for _, name := range names {
		// Resolve file identity before caching; Windows may obtain it lazily
		// from the path, which an atomic replacement can later change.
		info := stamps[name].info
		if !os.SameFile(info, info) {
			cacheable = false
		}
		fullPath := filepath.Join(cleanDir, name)
		data, err := os.ReadFile(fullPath)
		if err != nil {
			cacheable = false
			continue
		}
		src := string(data)
		f, err := parser.Parse(src)
		if err != nil {
			continue
		}
		hasExport := false
		for _, c := range f.Components {
			if _, exists := decls[c.Name]; !exists {
				lineIdx := c.Line - 1
				if lineIdx < 0 {
					lineIdx = 0
				}
				decls[c.Name] = &componentDecl{
					component: c,
					source:    src,
					location: map[string]any{
						"uri": pathToFileURI(fullPath),
						"range": lspRange{
							Start: lspPosition{Line: lineIdx, Character: 0},
							End:   lspPosition{Line: lineIdx, Character: len(c.Name) + 20},
						},
					},
				}
			}
			if c.Exported {
				hasExport = true
				items = append(items, completionItem{
					Label:  c.Name,
					Kind:   7,
					Detail: fmt.Sprintf("component from %s (mod %s)", name, f.Module),
				})
			}
		}
		for _, rb := range f.Routes {
			if rb.Exported {
				hasExport = true
			}
			if rb.Name != "" {
				if _, exists := decls[rb.Name]; !exists {
					lineIdx := rb.Line - 1
					if lineIdx < 0 {
						lineIdx = 0
					}
					decls[rb.Name] = &componentDecl{
						source: src,
						location: map[string]any{
							"uri": pathToFileURI(fullPath),
							"range": lspRange{
								Start: lspPosition{Line: lineIdx, Character: 0},
								End:   lspPosition{Line: lineIdx, Character: len(rb.Name) + 20},
							},
						},
					}
				}
			}
			if rb.Exported && rb.Name != "" {
				items = append(items, completionItem{
					Label:  rb.Name,
					Kind:   9,
					Detail: fmt.Sprintf("routes from %s (mod %s)", name, f.Module),
				})
			}
		}
		if hasExport && f.Module != "" && !seenModules[f.Module] {
			seenModules[f.Module] = true
			modules = append(modules, completionItem{
				Label:  f.Module,
				Kind:   9,
				Detail: fmt.Sprintf("GoX module (mod %s)", f.Module),
			})
		}
	}

	entry := &dirIndexEntry{
		stamps:  stamps,
		items:   items,
		modules: modules,
		decls:   decls,
	}
	if cacheable {
		dirIndexMu.Lock()
		dirIndexCache[cleanDir] = entry
		dirIndexMu.Unlock()
	}
	return entry
}

func exportedComponentsInDir(dir string) []completionItem {
	if pkgMF, ok := loadPackageMod(dir); ok {
		return packageExportedComponents(pkgMF)
	}
	idx := getDirIndex(dir)
	if idx == nil {
		return nil
	}
	return idx.items
}

func findModFileUp(startDir string) *modfile.ModFile {
	if startDir == "" {
		return nil
	}
	dir, err := filepath.Abs(startDir)
	if err != nil {
		return nil
	}
	for {
		if mf, err := modfile.Load(dir); err == nil {
			return mf
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

func uriToPath(uri string) string {
	return uriToPathForOS(uri, runtime.GOOS)
}

func uriToPathForOS(uri, goos string) string {
	if strings.HasPrefix(uri, "file://") {
		norm := uri
		if goos == "windows" {
			norm = "file://" + strings.ReplaceAll(strings.TrimPrefix(uri, "file://"), "\\", "/")
		}
		if u, err := url.Parse(norm); err == nil {
			p := u.Path
			if u.Host != "" && len(u.Host) == 2 && u.Host[1] == ':' {
				p = u.Host + p
			} else if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
				p = p[1:]
			}
			if goos == "windows" {
				return strings.ReplaceAll(p, "/", "\\")
			}
			return filepath.FromSlash(p)
		}
	}
	return uri
}

func loadPackageMod(dir string) (*modfile.ModFile, bool) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil, false
	}
	mf, err := modfile.Load(dir)
	if err != nil || !mf.IsPackage() {
		return nil, false
	}
	return mf, true
}

func packageExportedCSS(pkgMF *modfile.ModFile) []string {
	data, err := os.ReadFile(pkgMF.EntryPath())
	if err != nil {
		return nil
	}
	f, err := parser.Parse(string(data))
	if err != nil {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	for _, imp := range f.GoxImports {
		if !imp.IsExport || !imp.IsCSS {
			continue
		}
		for _, fn := range imp.Files {
			if !seen[fn] {
				seen[fn] = true
				out = append(out, fn)
			}
		}
	}
	sort.Strings(out)
	return out
}

func packageExportedComponents(pkgMF *modfile.ModFile) []completionItem {
	entryPath := pkgMF.EntryPath()
	data, err := os.ReadFile(entryPath)
	if err != nil {
		return nil
	}
	entryAST, err := parser.Parse(string(data))
	if err != nil {
		return nil
	}

	var items []completionItem
	seen := make(map[string]bool)
	addItem := func(item completionItem) {
		if !seen[item.Label] {
			seen[item.Label] = true
			items = append(items, item)
		}
	}

	for _, c := range entryAST.Components {
		if c.Exported {
			addItem(completionItem{
				Label:  c.Name,
				Kind:   7,
				Detail: fmt.Sprintf("component from %s (mod %s)", filepath.Base(entryPath), entryAST.Module),
			})
		}
	}
	for _, rb := range entryAST.Routes {
		if rb.Exported {
			addItem(completionItem{
				Label:  rb.Name,
				Kind:   7,
				Detail: fmt.Sprintf("routes from %s (mod %s)", filepath.Base(entryPath), entryAST.Module),
			})
		}
	}

	for _, imp := range entryAST.GoxImports {
		if !imp.IsExport || imp.IsCSS {
			continue
		}
		targetDir, rErr := pkgMF.Resolve(imp.From)
		if rErr != nil {
			continue
		}
		subItems := exportedComponentsInDir(targetDir)
		if imp.IsWildcard {
			for _, it := range subItems {
				addItem(it)
			}
			continue
		}
		byName := make(map[string]completionItem, len(subItems))
		for _, it := range subItems {
			byName[it.Label] = it
		}
		for _, req := range imp.Items {
			if it, ok := byName[req.Name]; ok {
				if req.Alias != "" {
					it.Label = req.Alias
				}
				addItem(it)
			}
		}
	}
	return items
}
