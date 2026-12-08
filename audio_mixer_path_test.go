package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestAudioRTPMixerIsReachableOnlyFromExplicitProofMode(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}

	fset := token.NewFileSet()
	callers := map[string][]string{
		"startAudioRTPMixer":         {},
		"runLocalAudioRung":          {},
		"runLocalAudioRungBothModes": {},
	}
	var mainDecl *ast.FuncDecl
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Body == nil {
				continue
			}
			if function.Name.Name == "main" {
				mainDecl = function
			}
			ast.Inspect(function.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				target, ok := call.Fun.(*ast.Ident)
				if ok {
					if _, tracked := callers[target.Name]; tracked {
						callers[target.Name] = append(callers[target.Name], function.Name.Name)
					}
				}
				return true
			})
		}
	}

	expected := map[string]string{
		"startAudioRTPMixer":         "runLocalAudioRung",
		"runLocalAudioRung":          "runLocalAudioRungBothModes",
		"runLocalAudioRungBothModes": "main",
	}
	for callee, wantCaller := range expected {
		got := callers[callee]
		sort.Strings(got)
		if len(got) != 1 || got[0] != wantCaller {
			t.Errorf("%s callers = %v, want only %s", callee, got, wantCaller)
		}
	}
	if mainDecl == nil {
		t.Fatal("main function not found")
	}

	proofModeDispatch := false
	ast.Inspect(mainDecl.Body, func(node ast.Node) bool {
		clause, ok := node.(*ast.CaseClause)
		if !ok {
			return true
		}
		for _, label := range clause.List {
			literal, ok := label.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING || strings.Trim(literal.Value, "\"") != "audio-rung1" {
				continue
			}
			for _, statement := range clause.Body {
				ast.Inspect(statement, func(node ast.Node) bool {
					call, ok := node.(*ast.CallExpr)
					if !ok {
						return true
					}
					target, ok := call.Fun.(*ast.Ident)
					if ok && target.Name == "runLocalAudioRungBothModes" {
						proofModeDispatch = true
					}
					return true
				})
			}
		}
		return true
	})
	if !proofModeDispatch {
		t.Fatal("audio mixer proof runner is not dispatched from the audio-rung1 mode")
	}
}
