package main

import "embed"

//go:embed assets/suite.rb
var RubySuite []byte

//go:embed assets/workflow.yml
var Workflow []byte

//go:embed assets/suite.mjs
var NpmSuite []byte

//go:embed assets/suite.py
var PythonSuite []byte

//go:embed assets/composer_suite.php
var ComposerSuite []byte

//go:embed assets/cargo_suite.py
var RustSuite []byte

//go:embed assets/gosuite/migration.go assets/gosuite/removal.go assets/gosuite/module.go assets/gosuite/tests.go assets/gosuite/*.sh go.mod go.sum
var goSuite embed.FS

//go:generate cp ../.agents/skills/commitkin-check/SKILL.md assets/commitkin-check.md
//go:embed assets/commitkin-check.md
var checkSkill []byte

//go:embed assets/downstream/*
var downstreamAssets embed.FS
