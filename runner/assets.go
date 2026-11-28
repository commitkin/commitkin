package main

import _ "embed"

//go:embed assets/suite.rb
var RubySuite []byte

//go:embed assets/workflow.yml
var Workflow []byte
