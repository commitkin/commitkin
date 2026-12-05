package main

import (
	"os"
	"strings"
	"testing"
)

func TestRustCargoInDocker(t *testing.T) {
	if os.Getenv("COMMITKIN_RUST_DOCKER") != "1" {
		t.Skip("set COMMITKIN_RUST_DOCKER=1 to run Cargo comparisons")
	}
	const manifest = `[package]
name = "shop"
version = "0.1.0"
edition = "2021"
[dependencies]
prices = { package = "itoa", version = "1", optional = true }
[features]
checkout = ["dep:prices"]
`
	const lock = `version = 4
[[package]]
name = "shop"
version = "0.1.0"
dependencies = ["itoa"]
[[package]]
name = "itoa"
version = "1.0.15"
source = "registry+https://github.com/rust-lang/crates.io-index"
checksum = "4a5f13b858c8d314ee3e8f639011f7ccefe71f97f96e50151fb991f267928e2c"
`
	const tests = `
#[test] fn unrelated() {}
#[test] #[should_panic] fn rejects() { panic!("no") }
#[cfg(feature = "checkout")]
#[test] fn checkout() { assert_eq!(prices::total(), 42); }
#[cfg(feature = "checkout")]
#[test] #[ignore] fn later() { assert_eq!(prices::total(), 0); }
`
	consumer := sourceArchive(t, map[string]string{"app/Cargo.toml": manifest, "app/Cargo.lock": lock, "app/src/lib.rs": tests})
	pack := func(version, value string) string {
		return sourceArchive(t, map[string]string{
			"crate/Cargo.toml": "[package]\nname='itoa'\nversion='" + version + "'\nedition='2021'",
			"crate/src/lib.rs": "pub fn total() -> u8 {" + value + "}",
		})
	}
	base := pack("1.0.15", "42")
	other := pack("1.0.16", "17")
	settings := settings{Image: "rust:1.100.1-bookworm"}
	c := inputs{packageFields: packageFields{Ecosystem: "rust", Package: "itoa", Manifest: "crate/Cargo.toml"}, Lockfile: "app/Cargo.lock",
		Command: []string{"cargo", "test", "--lib", "--features", "checkout", "checkout", "--", "--exact"}}
	report, err := compare(t.Context(), c, settings, sources{base, other, consumer})
	if verdict, _ := report.verdict(); err != nil || verdict != "regression" {
		t.Fatalf("expected named test regression after crate version change: %s %v", verdict, err)
	}
	failed := report.Candidate[0]
	if !strings.Contains(failed.Failure, "shop::checkout") || failed.SelectedVersion != "1.0.16" {
		t.Fatal(failed)
	}
	report.Candidate[1] = report.Base[0]
	report.Candidate[1].Artifact, report.Candidate[1].Installed = failed.Artifact, failed.Artifact
	if verdict, _ := report.verdict(); verdict != "flaky" {
		t.Fatalf("failure followed by a pass: %s", verdict)
	}
	c.Command = []string{"cargo", "test", "--lib", "--features", "checkout", "rejects", "--", "--exact"}
	c.Verify = true
	if _, err := compare(t.Context(), c, settings, sources{base, base, consumer}); err != nil {
		t.Fatalf("rejected a passing should-panic test: %v", err)
	}
	for _, test := range []struct {
		name    string
		command []string
	}{
		{"inactive dependency", []string{"cargo", "test", "--lib"}},
		{"ignored test", []string{"cargo", "test", "--features", "checkout", "--lib", "later"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			c.Command = test.command
			c.Verify = true
			if _, err := compare(t.Context(), c, settings, sources{base, base, consumer}); err == nil {
				t.Fatal("accepted an unverified selection")
			}
		})
	}
}
