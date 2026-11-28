package main

import (
	"os"
	"path/filepath"
	"testing"

	"transitlab/internal/sim"
)

func TestScenarioFilesRun(t *testing.T) {
	files, err := filepath.Glob("testdata/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no scenario files: %v", err)
	}
	for _, name := range files {
		t.Run(filepath.Base(name), func(t *testing.T) {
			dir := t.TempDir()
			if err := run(name, "", dir, 0, false, "", 0); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{sim.FileObserved, sim.FileTruth, sim.FileEvents, sim.FileManifest, sim.FilePlan} {
				if st, err := os.Stat(filepath.Join(dir, f)); err != nil || st.Size() == 0 {
					t.Errorf("%s missing or empty: %v", f, err)
				}
			}
		})
	}
}

func TestRunRequiresOutDir(t *testing.T) {
	if err := run("", "", "", 0, false, "", 0); err == nil {
		t.Fatal("run without -out succeeded")
	}
}
