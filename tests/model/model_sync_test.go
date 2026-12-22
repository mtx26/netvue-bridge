// Package model checks that the software model (docs/model) names the code.
package model

import (
	"errors"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The software model (docs/model) names the code: a Mermaid block whose first
// line is "%% sync: <kind> <targets>" must agree with it, so that the model
// cannot drift from the code unnoticed.
func TestModelMatchesCode(t *testing.T) {
	files, _ := filepath.Glob("../../docs/model/*.md")
	manager, netvue := checkPackage(t, "../../internal/manager"), checkPackage(t, "../../internal/netvue")
	block := regexp.MustCompile("(?s)```mermaid\n[^\n]*\n(?:\\s+direction \\w+\n)?\\s+%% sync: ([^\n]+)\n(.*?)```")
	checked := 0
	for _, file := range files {
		text, _ := os.ReadFile(file)
		for _, match := range block.FindAllStringSubmatch(string(text), -1) {
			checked++
			kind, targets, _ := strings.Cut(match[1], " ")
			where := filepath.Base(file) + " (" + match[1] + ")"
			switch kind {
			case "states":
				var inCode []string
				for _, target := range strings.Fields(targets) {
					inCode = append(inCode, assignedStrings(manager, target)...)
				}
				compare(t, where, "state", diagramStates(match[2]), inCode)
			case "go-classes":
				for class, members := range classMembers(match[2]) {
					pkg := manager
					if name, found := strings.CutPrefix(class, "netvue."); found {
						pkg, class = netvue, name
					}
					object := pkg.pkg.Scope().Lookup(class)
					if object == nil {
						t.Errorf("%s: class %s is not a type of the code", where, class)
						continue
					}
					for _, member := range members {
						if found, _, _ := types.LookupFieldOrMethod(object.Type(), true, object.Pkg(), member); found == nil {
							t.Errorf("%s: %s.%s is neither a field nor a method in the code", where, class, member)
						}
					}
				}
			case "data":
				classes := classMembers(match[2])
				compare(t, where, "SavedCamera field", classes["SavedCamera"], jsonNames(manager, "savedCamera"))
				compare(t, where, "AdminPassword field", classes["AdminPassword"], jsonNames(manager, "adminPassword"))
			}
		}
	}
	if checked == 0 {
		t.Fatal("no %% sync: block found in docs/model")
	}
}

type checkedPackage struct {
	pkg    *types.Package
	info   *types.Info
	syntax []*ast.File
}

// checkPackage type-checks a package of this module from source. Its imports
// are left out: the model only names this module's own types.
func checkPackage(t *testing.T, dir string) checkedPackage {
	fset := token.NewFileSet()
	packages, err := parser.ParseDir(fset, dir, func(info os.FileInfo) bool {
		return !strings.HasSuffix(info.Name(), "_test.go")
	}, 0)
	if err != nil || len(packages) != 1 {
		t.Fatalf("parse %s: %v", dir, err)
	}
	var result checkedPackage
	for _, parsed := range packages {
		for _, file := range parsed.Files {
			result.syntax = append(result.syntax, file)
		}
	}
	result.info = &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{}}
	config := types.Config{Importer: noImports{}, Error: func(error) {}}
	result.pkg, _ = config.Check(dir, fset, result.syntax, result.info)
	return result
}

type noImports struct{}

func (noImports) Import(string) (*types.Package, error) { return nil, errors.New("not loaded") }

// assignedStrings lists the constant strings the code gives to a field
// ("Type.field"), in assignments and composite literals.
func assignedStrings(checked checkedPackage, target string) []string {
	typeName, fieldName, _ := strings.Cut(target, ".")
	field, _, _ := types.LookupFieldOrMethod(checked.pkg.Scope().Lookup(typeName).Type(), true, checked.pkg, fieldName)
	var values []string
	add := func(key *ast.Ident, value ast.Expr) {
		if key != nil && checked.info.Uses[key] == field {
			if v := checked.info.Types[value].Value; v != nil && v.Kind() == constant.String {
				values = append(values, constant.StringVal(v))
			}
		}
	}
	for _, file := range checked.syntax {
		ast.Inspect(file, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.AssignStmt:
				for i, lhs := range node.Lhs {
					if selector, ok := lhs.(*ast.SelectorExpr); ok && len(node.Rhs) == len(node.Lhs) {
						add(selector.Sel, node.Rhs[i])
					}
				}
			case *ast.KeyValueExpr:
				key, _ := node.Key.(*ast.Ident)
				add(key, node.Value)
			}
			return true
		})
	}
	return values
}

var (
	transition = regexp.MustCompile(`(?m)^\s*(\S+)\s+-->\s+([^\s:]+)`)
	alias      = regexp.MustCompile(`(?m)^\s*state "([^"]+)" as (\w+)( \{)?`)
	pseudo     = regexp.MustCompile(`(?m)^\s*state (\w+) (?:<<choice>>|\{)`)
	classBlock = regexp.MustCompile("(?s)class `?([\\w.]+)`? \\{\n(.*?)\n\\s*\\}")
	member     = regexp.MustCompile(`(?m)^\s*[-+]?(\w+)`)
)

// diagramStates lists the states of a state diagram by their labels, without
// its pseudostates and composite states.
func diagramStates(diagram string) []string {
	labels, skip := map[string]string{"[*]": ""}, map[string]bool{}
	for _, match := range alias.FindAllStringSubmatch(diagram, -1) {
		labels[match[2]], skip[match[2]] = match[1], match[3] != ""
	}
	for _, match := range pseudo.FindAllStringSubmatch(diagram, -1) {
		skip[match[1]] = true
	}
	var states []string
	for _, match := range transition.FindAllStringSubmatch(diagram, -1) {
		for _, id := range match[1:] {
			label, aliased := labels[id]
			if !aliased {
				label = id
			}
			if label != "" && !skip[id] {
				states = append(states, label)
			}
		}
	}
	return states
}

// classMembers lists each class of a class diagram with its member names.
func classMembers(diagram string) map[string][]string {
	classes := map[string][]string{}
	for _, match := range classBlock.FindAllStringSubmatch(diagram, -1) {
		for _, name := range member.FindAllStringSubmatch(match[2], -1) {
			if !strings.HasPrefix(strings.TrimSpace(name[0]), "<<") {
				classes[match[1]] = append(classes[match[1]], name[1])
			}
		}
	}
	return classes
}

// jsonNames lists the JSON names of a struct type's fields, as stored.
func jsonNames(checked checkedPackage, typeName string) []string {
	fields := checked.pkg.Scope().Lookup(typeName).Type().Underlying().(*types.Struct)
	var names []string
	for i := range fields.NumFields() {
		name, _, _ := strings.Cut(reflect.StructTag(fields.Tag(i)).Get("json"), ",")
		names = append(names, name)
	}
	return names
}

func compare(t *testing.T, where, what string, model, code []string) {
	t.Helper()
	slices.Sort(model)
	slices.Sort(code)
	model, code = slices.Compact(model), slices.Compact(code)
	for _, name := range code {
		if !slices.Contains(model, name) {
			t.Errorf("%s %q is in the code but missing from %s", what, name, where)
		}
	}
	for _, name := range model {
		if !slices.Contains(code, name) {
			t.Errorf("%s %q is in %s but not in the code", what, name, where)
		}
	}
}
