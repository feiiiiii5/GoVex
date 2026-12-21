package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func BenchmarkProjectGoImportsSDK(b *testing.B) {
	for _, matched := range []bool{false, true} {
		name := "no_match"
		if matched {
			name = "early_match"
		}
		b.Run(name, func(b *testing.B) {
			dir := b.TempDir()
			for i := 0; i < 192; i++ {
				p := filepath.Join(dir, fmt.Sprintf("file%03d.go", i))
				content := "package demo\nimport \"strings\"\n"
				if matched && i == 0 {
					content = "package demo\nimport \"govex/styles\"\n"
				}
				if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
					b.Fatal(err)
				}
			}
			builder, err := NewBuilder(dir)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if actual := builder.projectGoImportsSDK(); actual != matched {
					b.Fatalf("projectGoImportsSDK() = %v, want %v", actual, matched)
				}
			}
		})
	}
}
