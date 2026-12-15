// Package archtest checks the package rules of the Go layout (docs/go-rewrite/features.md, "Go layout"; the Go
// side of the Kotlin src/architectureTest). It parses the imports of every non-test Go file of the module with
// go/parser, so it needs no build and sees a rule broken by a package that does not compile yet.
package archtest
