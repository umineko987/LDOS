package reviews

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWorkerPythonPATHAndExplicitPath(t *testing.T) {
	for _, tc := range []struct {
		name, want string
	}{{"bare PATH command", "ready"}, {"missing explicit path", "failed"}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, true)
			f.crawl("crawl")
			f.file("a.jpg")
			f.file("b.jpg")
			f.process("manual")
			const name = "fixture-python"
			bin := t.TempDir()
			if err := os.Symlink(f.s.deps.Dedup.PythonExecutable, filepath.Join(bin, name)); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin)
			if _, err := exec.LookPath(name); err != nil {
				t.Fatal(err)
			}
			f.s.deps.Dedup.PythonExecutable = name
			if tc.want == "failed" {
				f.s.deps.Dedup.PythonExecutable = filepath.Join(t.TempDir(), name)
			}
			row, err := f.s.StartCrawl(f.ctx, "crawl")
			assertStatus(t, row, "pending", err)
			_, err = f.s.RunOnce(f.ctx)
			if (err == nil) != (tc.want == "ready") {
				t.Fatalf("RunOnce: %v", err)
			}
			row, err = f.s.GetCrawl(f.ctx, "crawl")
			assertStatus(t, row, tc.want, err)
		})
	}
}
