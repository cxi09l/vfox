/*
 *    Copyright 2026 Han Li and contributors
 *
 *    Licensed under the Apache License, Version 2.0 (the "License");
 *    you may not use this file except in compliance with the License.
 *    You may obtain a copy of the License at
 *
 *      http://www.apache.org/licenses/LICENSE-2.0
 *
 *    Unless required by applicable law or agreed to in writing, software
 *    distributed under the License is distributed on an "AS IS" BASIS,
 *    WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *    See the License for the specific language governing permissions and
 *    limitations under the License.
 */

package commands

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// When `unuse -g` cannot save the global config, the SDK has to stay as it was
// for every command that reads it: the config still names the version, and the
// link that `vfox env` puts on PATH still exists.
func TestUnuseGlobalKeepsTheVersionWorkingWhenTheConfigCannotBeSaved(t *testing.T) {
	// A root user can write to a read-only file.
	if os.Geteuid() == 0 {
		t.Skip("root can write to a read-only file")
	}
	f := newCLIFixture(t, false)
	f.installOnDisk(t, "alpha", "1.0.0", "alphatool")
	f.run(t, "use", "-g", "alpha@1.0.0").mustSucceed(t, "use -g alpha@1.0.0")

	// VfoxToml.SaveToPath writes the global config in place with os.WriteFile,
	// so a read-only file is enough to make the save fail.
	globalConfig := filepath.Join(f.userHome, ".vfox.toml")
	must(t, os.Chmod(globalConfig, 0o444))
	t.Cleanup(func() { _ = os.Chmod(globalConfig, 0o644) })

	out := f.run(t, "unuse", "-g", "alpha").mustFail(t, "unuse -g alpha with a read-only config").output()
	mustContain(t, "unuse", out, "failed to save configs")
	mustNotContain(t, "unuse", out, "Unset alpha successfully")

	mustContain(t, "global config", readFile(t, globalConfig), `alpha = "1.0.0"`)
	link := filepath.Join(f.userHome, "sdks", "alpha")
	if _, err := os.Stat(link); err != nil {
		t.Fatalf("the link of alpha is gone after the failed unuse: %v", err)
	}

	out = colorSequence.ReplaceAllString(f.run(t, "current", "alpha").mustSucceed(t, "current alpha").output(), "")
	mustContain(t, "current alpha", out, "-> 1.0.0")
	path := pathOf(t, f.run(t, "env", "-s", "bash").mustSucceed(t, "env -s bash"))
	if want := shellPath(filepath.Join(link, "bin")); !slices.Contains(path, want) {
		t.Errorf("env -s bash puts %v on PATH, want %s", strings.Join(path, ":"), want)
	}
}

// `use` and `unuse` change only the line of the tool they set or remove in a
// .vfox.toml: the other lines keep their order, comments and formatting.
func TestUseAndUnuseKeepTheRestOfTheProjectConfigAsWritten(t *testing.T) {
	f := newCLIFixture(t, false)
	f.installOnDisk(t, "alpha", "1.0.0", "alphatool")
	f.installOnDisk(t, "alpha", "2.0.0", "alphatool")
	config := filepath.Join(f.work, ".vfox.toml")
	written := "[tools]\n# the API server\nnodejs = \"20.0.0\"\nerlang = \"26.2\" # pinned\n\njava = { version = \"21\", vendor = \"openjdk\" }\n"
	must(t, os.WriteFile(config, []byte(written), 0644))

	f.run(t, "use", "-p", "alpha@1.0.0").mustSucceed(t, "use -p alpha@1.0.0")
	if got, want := readFile(t, config), written+"alpha = \"1.0.0\"\n"; got != want {
		t.Errorf(".vfox.toml after use -p alpha@1.0.0 = %q, want %q", got, want)
	}
	f.run(t, "use", "-p", "alpha@2.0.0").mustSucceed(t, "use -p alpha@2.0.0")
	if got, want := readFile(t, config), written+"alpha = \"2.0.0\"\n"; got != want {
		t.Errorf(".vfox.toml after use -p alpha@2.0.0 = %q, want %q", got, want)
	}
	f.run(t, "unuse", "-p", "alpha").mustSucceed(t, "unuse -p alpha")
	if got := readFile(t, config); got != written {
		t.Errorf(".vfox.toml after unuse -p alpha = %q, want %q", got, written)
	}
}

func TestProjectUseAndUnusePreserveToolVersions(t *testing.T) {
	for _, tc := range []struct {
		name, legacy string
		migrates     bool
	}{
		{"comment only", "# Keep this note for asdf.\n", false},
		{"fallback versions", "python 3.12.0 3.11.0\n", false},
		{"one supported version", "python 3.12.0\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCLIFixtureWithoutRegistryGuard(t, false)
			legacy := filepath.Join(f.work, ".tool-versions")
			config := filepath.Join(f.work, ".vfox.toml")
			must(t, os.WriteFile(legacy, []byte(tc.legacy), 0644))

			f.run(t, "unuse", "-p", "alpha").mustSucceed(t, "unuse -p alpha")
			if got := readFile(t, legacy); got != tc.legacy {
				t.Errorf(".tool-versions after unuse = %q, want %q", got, tc.legacy)
			}
			if !tc.migrates && exists(config) {
				t.Error("unsetting an absent SDK created an empty .vfox.toml")
			}
			// Use the ordinary project command and keep the legacy file unchanged.
			f.run(t, "use", "-p", "alpha@system").mustSucceed(t, "use -p alpha@system")
			if got := readFile(t, legacy); got != tc.legacy {
				t.Errorf(".tool-versions after use = %q, want %q", got, tc.legacy)
			}
			mustContain(t, "project config", readFile(t, config), `alpha = "system"`)
			if tc.migrates {
				mustContain(t, "migrated existing tool", readFile(t, config), `python = "3.12.0"`)
			}
		})
	}
}

func TestProjectUnuseCannotSaveIntoToolVersionsAfterMigrationFails(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires a directory made read-only with POSIX permissions")
	}
	f := newCLIFixtureWithoutRegistryGuard(t, false)
	legacy := filepath.Join(f.work, ".tool-versions")
	config := filepath.Join(f.work, ".vfox.toml")
	original := "alpha system\n"
	must(t, os.WriteFile(legacy, []byte(original), 0644))
	must(t, os.Chmod(f.work, 0555))
	t.Cleanup(func() { _ = os.Chmod(f.work, 0755) })

	// The directory cannot accept a new TOML file but the existing legacy
	// file is writable. There must be no fallback write to the legacy file.
	f.run(t, "unuse", "-p", "alpha").mustSucceed(t, "unuse -p alpha")
	if got := readFile(t, legacy); got != original {
		t.Errorf(".tool-versions = %q, want %q", got, original)
	}
	if exists(config) {
		t.Error("unsetting the tool created a TOML file in a read-only directory")
	}

	current := f.run(t, "current", "alpha").mustSucceed(t, "current alpha after failed migration").output()
	mustContain(t, "legacy selection after failed migration", colorSequence.ReplaceAllString(current, ""), "-> system")

	out := f.run(t, "use", "-p", "alpha@system").mustFail(t, "use -p alpha@system").output()
	mustContain(t, "use with failed migration", out, "failed to write vfox.toml")
	if got := readFile(t, legacy); got != original {
		t.Errorf(".tool-versions after failed use = %q, want %q", got, original)
	}
}

// Project and global configurations share the loader and save path logic.
func TestGlobalUnusePreservesToolVersions(t *testing.T) {
	f := newCLIFixture(t, false)
	legacy := filepath.Join(f.userHome, ".tool-versions")
	original := "# Managed by another tool.\npython 3.12.0 3.11.0\n"
	must(t, os.WriteFile(legacy, []byte(original), 0644))

	f.run(t, "unuse", "-g", "alpha").mustSucceed(t, "unuse -g alpha")
	if got := readFile(t, legacy); got != original {
		t.Errorf("global .tool-versions = %q, want %q", got, original)
	}
	if exists(filepath.Join(f.userHome, ".vfox.toml")) {
		t.Error("unsetting an absent global SDK created an empty .vfox.toml")
	}
}
