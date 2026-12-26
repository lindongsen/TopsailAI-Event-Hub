package unit

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The wire contract between Event Hub and an action adaptor is written twice on
// purpose. An adaptor is an independent program that may live in its own
// repository, so it cannot import a package from the Event Hub module; it carries
// its own copy of the contract instead.
//
// Duplication is only safe while a test proves the copies agree. Without this, a
// field renamed on one side produces an adaptor that answers a question the
// service did not ask, and the failure surfaces as a delivery that silently does
// the wrong thing rather than as a build error.
const (
	serviceProtocolSource = "src/adaptors/protocol.go"
	adaptorProtocolSource = "adaptors/shared/protocol/protocol.go"
)

// contractConstants are the constants that define the contract.
//
// They are listed explicitly rather than discovered, so a constant added to one
// copy and forgotten in the other fails here instead of at runtime.
var contractConstants = []string{
	"ProtocolVersion",
	"ActionValidate",
	"ActionExecute",
	"MaxResponseBytes",
	"MaxReasonBytes",
	"MaxResultBytes",
}

// contractTypes are the types that define the shape of a message.
var contractTypes = []string{"ChannelRef", "Request", "Response"}

// contractFunctions are the functions that move a message across the wire.
//
// The adaptor copy also carries helpers the service has no use for, such as the
// response writer and the success and failure builders. Those are the adaptor's
// own concern, so the service side is compared as a subset rather than as an
// equal set.
var contractFunctions = []string{"EncodeRequest", "DecodeResponse"}

// protocolContract is the wire contract extracted from one copy of the source.
type protocolContract struct {
	// consts maps a constant name to its rendered value expression.
	consts map[string]string
	// types maps a type name to its rendered declaration, tags included.
	types map[string]string
	// funcs maps a function name to its rendered declaration, body included.
	funcs map[string]string
}

// repositoryRoot locates the repository root from this test file's own location.
//
// The path is derived from the test file rather than the working directory so the
// test passes no matter which directory the go tool was invoked from.
func repositoryRoot(t *testing.T) string {
	t.Helper()

	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok, "cannot locate the test file")

	// This file lives at <root>/tests/unit/, so three directory steps reach the
	// repository root.
	return filepath.Dir(filepath.Dir(filepath.Dir(thisFile)))
}

// renderSource renders one syntax node back to Go source.
//
// Rendering the node rather than slicing the original text means a difference in
// comments, indentation, or line wrapping is not reported as a contract drift.
func renderSource(t *testing.T, fset *token.FileSet, node ast.Node) string {
	t.Helper()

	var buffer strings.Builder
	require.NoError(t, printer.Fprint(&buffer, fset, node))
	return buffer.String()
}

// parseProtocolContract reads one copy of the protocol source and extracts the
// declarations that define the wire contract.
func parseProtocolContract(t *testing.T, path string) protocolContract {
	t.Helper()

	raw, err := os.ReadFile(path)
	require.NoError(t, err, "read the protocol source")

	fset := token.NewFileSet()
	// Comments are deliberately not parsed. The two copies explain the same
	// contract in their own words, and a difference in wording is not a difference
	// in the contract. Parsing them would report every reworded comment as drift.
	file, err := parser.ParseFile(fset, path, raw, 0)
	require.NoError(t, err, "parse the protocol source")

	contract := protocolContract{
		consts: map[string]string{},
		types:  map[string]string{},
		funcs:  map[string]string{},
	}

	for _, decl := range file.Decls {
		switch typed := decl.(type) {
		case *ast.FuncDecl:
			// A method is not part of the contract; the contract is a set of
			// package-level functions both sides call the same way.
			if typed.Recv != nil {
				continue
			}
			contract.funcs[typed.Name.Name] = renderSource(t, fset, typed)
		case *ast.GenDecl:
			collectContractDeclarations(t, fset, typed, contract)
		}
	}

	return contract
}

// collectContractDeclarations records the constants and types one declaration
// group contributes to the contract.
func collectContractDeclarations(t *testing.T, fset *token.FileSet, decl *ast.GenDecl, contract protocolContract) {
	t.Helper()

	switch decl.Tok {
	case token.CONST:
		for _, spec := range decl.Specs {
			valueSpec, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for index, name := range valueSpec.Names {
				if index >= len(valueSpec.Values) {
					continue
				}
				contract.consts[name.Name] = renderSource(t, fset, valueSpec.Values[index])
			}
		}
	case token.TYPE:
		for _, spec := range decl.Specs {
			typeSpec, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			contract.types[typeSpec.Name.Name] = renderSource(t, fset, typeSpec)
		}
	}
}

// TestProtocolCopiesDeclareTheSameContract proves the service copy and the
// adaptor copy of the wire contract agree.
//
// The constants and the message types must match exactly: a contract with two
// different shapes is not a contract. The functions are compared as a subset
// because the adaptor copy legitimately carries helpers the service does not
// need.
func TestProtocolCopiesDeclareTheSameContract(t *testing.T) {
	root := repositoryRoot(t)

	service := parseProtocolContract(t, filepath.Join(root, serviceProtocolSource))
	adaptor := parseProtocolContract(t, filepath.Join(root, adaptorProtocolSource))

	for _, name := range contractConstants {
		require.Contains(t, service.consts, name, "the service copy must declare %s", name)
		require.Contains(t, adaptor.consts, name, "the adaptor copy must declare %s", name)
		assert.Equal(t, service.consts[name], adaptor.consts[name],
			"constant %s drifted between the two copies", name)
	}

	for _, name := range contractTypes {
		require.Contains(t, service.types, name, "the service copy must declare type %s", name)
		require.Contains(t, adaptor.types, name, "the adaptor copy must declare type %s", name)
		assert.Equal(t, service.types[name], adaptor.types[name],
			"type %s drifted between the two copies", name)
	}

	for _, name := range contractFunctions {
		require.Contains(t, service.funcs, name, "the service copy must declare %s", name)
		require.Contains(t, adaptor.funcs, name, "the adaptor copy must declare %s", name)
		assert.Equal(t, service.funcs[name], adaptor.funcs[name],
			"function %s drifted between the two copies", name)
	}
}

// TestProtocolCopiesDeclareTheSameContractSurface proves neither copy carries a
// contract item the other does not know about.
//
// The constant and type sets are compared in both directions. A constant added on
// one side only would be a contract the other side cannot honour, and a type
// added on one side only would be a message one side cannot parse.
func TestProtocolCopiesDeclareTheSameContractSurface(t *testing.T) {
	root := repositoryRoot(t)

	service := parseProtocolContract(t, filepath.Join(root, serviceProtocolSource))
	adaptor := parseProtocolContract(t, filepath.Join(root, adaptorProtocolSource))

	assert.ElementsMatch(t, contractConstants, keysOf(service.consts),
		"the service copy declares an unexpected set of constants")
	assert.ElementsMatch(t, contractConstants, keysOf(adaptor.consts),
		"the adaptor copy declares an unexpected set of constants")

	assert.ElementsMatch(t, contractTypes, keysOf(service.types),
		"the service copy declares an unexpected set of types")
	assert.ElementsMatch(t, contractTypes, keysOf(adaptor.types),
		"the adaptor copy declares an unexpected set of types")
}

// TestProtocolVersionIsTheDocumentedContract proves the version string is the one
// both sides state on every message.
//
// The value is asserted literally because it is the identifier an independent
// adaptor project is built against. Changing it is a breaking change to every
// adaptor in the wild, so it must not move by accident.
func TestProtocolVersionIsTheDocumentedContract(t *testing.T) {
	root := repositoryRoot(t)

	for _, source := range []string{serviceProtocolSource, adaptorProtocolSource} {
		contract := parseProtocolContract(t, filepath.Join(root, source))
		assert.Equal(t, `"event_hub.action.v1"`, contract.consts["ProtocolVersion"],
			"%s must state the published protocol version", source)
	}
}

// keysOf returns the keys of a string map.
func keysOf(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	return keys
}
