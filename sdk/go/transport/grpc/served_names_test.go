// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package grpc

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	iampb "github.com/jeremyhahn/go-quicbaas/api/proto/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/apimodule"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

const sdkModulePath = "github.com/jeremyhahn/go-quicbaas/sdk/go"

// unservedCalls are the client services whose unary calls this transport still
// opens under their SDK name, which no server registers. The walk fails when
// one is no longer opened, so an entry goes away with its repair.
var unservedCalls = []string{
	"quicbaas.ACME",
	"quicbaas.Capabilities",
	"quicbaas.ObjectStorage",
	"quicbaas.Ollama",
}

// unregisteredClients are the generated clients this transport uses for a
// service the server deliberately leaves unregistered (pkg/apimodule
// TestModule_RegisterGRPC_ObjectTransferServiceDeferred).
var unregisteredClients = []string{pb.ObjectTransferService_ServiceDesc.ServiceName}

// servedMethods returns the full name of every method the server registers.
func servedMethods(t *testing.T) map[string]bool {
	t.Helper()
	log, err := logger.New(logger.LogConfig{Level: "error", Format: "json", Output: "stdout"})
	require.NoError(t, err)
	module, err := apimodule.NewModule(func() service.QuicBaaS { return nil }, log)
	require.NoError(t, err)
	server := grpc.NewServer()
	module.RegisterGRPC(server)
	// The Unix socket's server adds MFAService (pkg/server/iam_init.go).
	iampb.RegisterMFAServiceServer(server, iampb.UnimplementedMFAServiceServer{})

	served := make(map[string]bool)
	for name, info := range server.GetServiceInfo() {
		for _, m := range info.Methods {
			served["/"+name+"/"+m.Name] = true
		}
	}

	// The node serves the go-xkms keystore beside the module. The package
	// under test links its protobuf package, so its descriptor is read from
	// the registry instead of importing go-xkms below its SDK.
	desc, err := protoregistry.GlobalFiles.FindDescriptorByName("xkms.v1.KeystoreService")
	require.NoError(t, err)
	keystore, ok := desc.(protoreflect.ServiceDescriptor)
	require.True(t, ok, "xkms.v1.KeystoreService is not a service")
	methods := keystore.Methods()
	require.Positive(t, methods.Len(), "xkms.v1.KeystoreService has no methods")
	for i := range methods.Len() {
		served["/"+string(keystore.FullName())+"/"+string(methods.Get(i).Name())] = true
	}
	return served
}

// TestClientNames_EveryOneOpenedIsServed walks every service and method the
// SDK clients name in a transport request. Whatever RPC the transport opens
// for a name must be one the server registers.
func TestClientNames_EveryOneOpenedIsServed(t *testing.T) {
	served := servedMethods(t)
	names := clientNames(t)
	tr, rec := newRecordedTransport(t)

	unserved := make(map[string]bool)
	services := make(map[string]bool)
	for _, n := range names {
		services[n.service] = true
		var err error
		if n.stream {
			_, err = tr.RequestStream(context.Background(), n.service, n.method, nil)
		} else {
			_, err = tr.Request(context.Background(), n.service, n.method, nil)
		}
		// The recorder fails every RPC, so no name can succeed.
		assert.Error(t, err, "%s/%s", n.service, n.method)
		for _, path := range rec.take() {
			switch {
			case served[path]:
			case !n.stream && path == "/"+n.service+"/"+n.method && slices.Contains(unservedCalls, n.service):
				unserved[n.service] = true
			default:
				t.Errorf("%s/%s (stream %t) opens %s, which the server does not register", n.service, n.method, n.stream, path)
			}
		}
	}
	for _, svc := range unservedCalls {
		assert.True(t, unserved[svc], "%s is no longer opened under its SDK name: drop it from unservedCalls", svc)
	}
	// Guard the walk itself: it must see the clients it exists for.
	assert.Contains(t, names, clientName{service: kvServicePrefix, method: "Watch", stream: true})
	assert.Contains(t, names, clientName{service: kvServicePrefix, method: "Put"})
	assert.Greater(t, len(services), 40, "the walk lost client services")
}

// TestGeneratedClients_EveryMethodIsServed covers the other half of a request:
// the handlers convert it and call a generated client, or invoke a generated
// method name. Every method of every generated client they hold, and every name
// they invoke, must be one the server registers, and no handler opens an RPC
// under a name of its own.
func TestGeneratedClients_EveryMethodIsServed(t *testing.T) {
	served := servedMethods(t)
	constructor := regexp.MustCompile(`^New(\w+)Client$`)
	fullMethod := regexp.MustCompile(`^(\w+)_(\w+)_FullMethodName$`)

	files := parseDir(t, ".")
	// KMS, crypto, secrets and scheduler requests go through the server
	// package's client, on this transport's connection.
	for name, file := range parseDir(t, filepath.Join("..", "..", "..", "..", "pkg", "api", "grpc")) {
		if base := filepath.Base(name); strings.HasPrefix(base, "client") || base == "pool.go" {
			files[name] = file
		}
	}

	used := make(map[string]bool)
	var rawCallers []string
	invoked := 0
	for _, file := range files {
		imports := fileImports(file)
		for _, decl := range file.Decls {
			ast.Inspect(decl, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if (sel.Sel.Name == "Invoke" || sel.Sel.Name == "NewStream") && len(call.Args) >= 3 {
					// Invoke takes the name second, NewStream third.
					name := call.Args[1]
					if sel.Sel.Name == "NewStream" {
						name = call.Args[2]
					}
					pkg, constant := selectorParts(name)
					match := fullMethod.FindStringSubmatch(constant)
					if match == nil {
						rawCallers = append(rawCallers, declName(decl))
						return true
					}
					desc := findService(imports[pkg], match[1])
					if assert.NotNil(t, desc, "no descriptor for %s.%s", imports[pkg], constant) {
						path := "/" + string(desc.FullName()) + "/" + match[2]
						assert.True(t, served[path], "%s opens %s, which the server does not register", declName(decl), path)
						invoked++
					}
					return true
				}
				pkg, isIdent := sel.X.(*ast.Ident)
				match := constructor.FindStringSubmatch(sel.Sel.Name)
				if !isIdent || match == nil || !strings.Contains(imports[pkg.Name], "/proto") {
					return true
				}
				desc := findService(imports[pkg.Name], match[1])
				if assert.NotNil(t, desc, "no descriptor for %s.%s", imports[pkg.Name], sel.Sel.Name) {
					used[string(desc.FullName())] = true
				}
				return true
			})
		}
	}

	for svc := range used {
		if slices.Contains(unregisteredClients, svc) {
			continue
		}
		desc, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(svc))
		require.NoError(t, err)
		methods := desc.(protoreflect.ServiceDescriptor).Methods()
		for i := range methods.Len() {
			path := "/" + svc + "/" + string(methods.Get(i).Name())
			assert.True(t, served[path], "the client can call %s, which the server does not register", path)
		}
	}
	for _, svc := range unregisteredClients {
		assert.True(t, used[svc], "%s is no longer used: drop it from unregisteredClients", svc)
		for path := range served {
			assert.False(t, strings.HasPrefix(path, "/"+svc+"/"), "%s is served: drop it from unregisteredClients", svc)
		}
	}
	assert.True(t, used[pb.QuicBaaS_ServiceDesc.ServiceName])
	assert.Positive(t, invoked, "the walk lost the invoked method names")
	// The unary fallback for a service without a handler, which
	// TestClientNames_EveryOneOpenedIsServed walks.
	assert.Equal(t, []string{"doRequest"}, rawCallers)
}

// selectorParts splits a pkg.Name expression; both are empty for any other.
func selectorParts(expr ast.Expr) (pkg, name string) {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return "", ""
	}
	x, ok := sel.X.(*ast.Ident)
	if !ok {
		return "", ""
	}
	return x.Name, sel.Sel.Name
}

// findService returns the descriptor of the service whose generated client
// lives in the Go package importPath.
func findService(importPath, name string) protoreflect.ServiceDescriptor {
	var found protoreflect.ServiceDescriptor
	protoregistry.GlobalFiles.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		opts, ok := fd.Options().(interface{ GetGoPackage() string })
		if !ok {
			return true
		}
		goPackage, _, _ := strings.Cut(opts.GetGoPackage(), ";")
		if goPackage != importPath {
			return true
		}
		found = fd.Services().ByName(protoreflect.Name(name))
		return found == nil
	})
	return found
}

// clientName is one service and method an SDK client passes to a transport.
type clientName struct {
	service, method string
	stream          bool
}

// clientNames reads the SDK client sources and returns every service and
// method they pass to Transport.Request and Transport.RequestStream. A name
// the reader cannot resolve to its literals fails the test.
func clientNames(t *testing.T) []clientName {
	t.Helper()
	root := filepath.Join("..", "..")
	src := &sdkSource{packages: map[string]*sdkPackage{}}
	src.add(sdkModulePath, parseDir(t, root))
	require.NoError(t, filepath.WalkDir(filepath.Join(root, "client"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		src.add(sdkModulePath+"/"+filepath.ToSlash(rel), parseDir(t, path))
		return nil
	}))

	seen := make(map[clientName]bool)
	for importPath, pkg := range src.packages {
		for _, c := range pkg.calls {
			verb := calleeName(c.call)
			if (verb != "Request" && verb != "RequestStream") || len(c.call.Args) != 4 {
				continue
			}
			if c.fn != nil && (c.fn.Name.Name == "Request" || c.fn.Name.Name == "RequestStream") {
				continue // a wrapper passing on its own caller's names
			}
			services := src.values(pkg, c.site, c.call.Args[1], nil)
			methods := src.values(pkg, c.site, c.call.Args[2], nil)
			if len(services) == 0 || len(methods) == 0 {
				t.Errorf("%s: cannot resolve the names of the %s call in %s", importPath, verb, declName(c.fn))
			}
			for _, svc := range services {
				for _, method := range methods {
					seen[clientName{service: svc, method: method, stream: verb == "RequestStream"}] = true
				}
			}
		}
	}
	names := make([]clientName, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		return names[i].service+"/"+names[i].method < names[j].service+"/"+names[j].method
	})
	return names
}

// sdkSource resolves string expressions in the SDK's parsed packages.
type sdkSource struct {
	packages map[string]*sdkPackage
}

type sdkPackage struct {
	consts map[string]constant
	calls  []callSite
}

// site is where an expression stands: its file and enclosing function.
type site struct {
	file *ast.File
	fn   *ast.FuncDecl
}

type constant struct {
	site
	value ast.Expr
}

type callSite struct {
	site
	call *ast.CallExpr
}

func (s *sdkSource) add(importPath string, files map[string]*ast.File) {
	pkg := &sdkPackage{consts: map[string]constant{}}
	for _, file := range files {
		for _, decl := range file.Decls {
			fn, _ := decl.(*ast.FuncDecl)
			at := site{file: file, fn: fn}
			ast.Inspect(decl, func(node ast.Node) bool {
				switch n := node.(type) {
				case *ast.CallExpr:
					pkg.calls = append(pkg.calls, callSite{site: at, call: n})
				case *ast.ValueSpec:
					for i, name := range n.Names {
						if fn == nil && i < len(n.Values) {
							pkg.consts[name.Name] = constant{site: at, value: n.Values[i]}
						}
					}
				}
				return true
			})
		}
	}
	s.packages[importPath] = pkg
}

// values returns the strings expr can hold: a literal, a constant, or, for a
// parameter, what the package's callers pass. It returns nil when any source
// of a value is not one of these.
func (s *sdkSource) values(pkg *sdkPackage, at site, expr ast.Expr, visiting []ast.Expr) []string {
	if pkg == nil || slices.Contains(visiting, expr) {
		return nil
	}
	visiting = append(visiting, expr)
	switch e := expr.(type) {
	case *ast.BasicLit:
		if value, err := strconv.Unquote(e.Value); err == nil {
			return []string{value}
		}
	case *ast.SelectorExpr:
		alias, name := selectorParts(e)
		return s.constant(s.packages[fileImports(at.file)[alias]], name, visiting)
	case *ast.Ident:
		if value := localConst(at.fn, e.Name); value != nil {
			return s.values(pkg, at, value, visiting)
		}
		index := paramIndex(at.fn, e.Name)
		if index < 0 {
			return s.constant(pkg, e.Name, visiting)
		}
		var values []string
		for _, c := range pkg.calls {
			if calleeName(c.call) != at.fn.Name.Name || len(c.call.Args) <= index {
				continue
			}
			passed := s.values(pkg, c.site, c.call.Args[index], visiting)
			if passed == nil {
				return nil
			}
			values = append(values, passed...)
		}
		return values
	}
	return nil
}

func (s *sdkSource) constant(pkg *sdkPackage, name string, visiting []ast.Expr) []string {
	if pkg == nil {
		return nil
	}
	c, ok := pkg.consts[name]
	if !ok {
		return nil
	}
	return s.values(pkg, c.site, c.value, visiting)
}

// localConst returns the value of the constant fn declares as name, or nil.
func localConst(fn *ast.FuncDecl, name string) ast.Expr {
	if fn == nil || fn.Body == nil {
		return nil
	}
	var value ast.Expr
	ast.Inspect(fn.Body, func(node ast.Node) bool {
		decl, ok := node.(*ast.GenDecl)
		if !ok || decl.Tok != token.CONST {
			return true
		}
		for _, spec := range decl.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, ident := range vs.Names {
				if ident.Name == name && i < len(vs.Values) {
					value = vs.Values[i]
				}
			}
		}
		return true
	})
	return value
}

// paramIndex returns the position of the parameter called name, or -1.
func paramIndex(fn *ast.FuncDecl, name string) int {
	if fn == nil {
		return -1
	}
	index := 0
	for _, field := range fn.Type.Params.List {
		for _, param := range field.Names {
			if param.Name == name {
				return index
			}
			index++
		}
	}
	return -1
}

// calleeName returns the bare name of the function or method a call names.
func calleeName(call *ast.CallExpr) string {
	fun := call.Fun
	switch generic := fun.(type) {
	case *ast.IndexExpr:
		fun = generic.X
	case *ast.IndexListExpr:
		fun = generic.X
	}
	switch f := fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}

func declName(decl ast.Decl) string {
	if fn, ok := decl.(*ast.FuncDecl); ok && fn != nil {
		return fn.Name.Name
	}
	return "a package-level declaration"
}

// fileImports maps each name a file refers to a package by to its import path.
func fileImports(file *ast.File) map[string]string {
	imports := make(map[string]string, len(file.Imports))
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		name := path[strings.LastIndex(path, "/")+1:]
		if spec.Name != nil {
			name = spec.Name.Name
		}
		imports[name] = path
	}
	return imports
}

// parseDir parses the non-test Go files of one directory.
func parseDir(t *testing.T, dir string) map[string]*ast.File {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	require.NoError(t, err)
	files := make(map[string]*ast.File, len(paths))
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		files[path] = file
	}
	return files
}
