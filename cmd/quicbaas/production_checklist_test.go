// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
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

package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/config"
	"github.com/jeremyhahn/go-quicbaas/pkg/util/metrics"
)

// The production checklist and the alert rules it deploys, held to the code
// (go-quicbaas#1696).
const (
	checklistFile = "../../docs/deployment/production-checklist.md"
	alertsFile    = "../../deployments/prometheus/alerts.yml"
)

// fencedBlocks returns the body of every fenced block of doc in language lang.
func fencedBlocks(doc, lang string) []string {
	var blocks, body []string
	open := ""
	for _, line := range strings.Split(doc, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case open == "" && strings.HasPrefix(trimmed, "```"):
			open, body = trimmed, nil
		case open != "" && trimmed == "```":
			if open == "```"+lang {
				blocks = append(blocks, strings.Join(body, "\n"))
			}
			open = ""
		case open != "":
			body = append(body, line)
		}
	}
	return blocks
}

// inertKeys are configuration keys the loader accepts and the daemon never
// applies: the embedded node takes no value from them. An example that sets
// one promises the operator an effect that does not happen.
var inertKeys = []string{
	"raft.election_rtt", "raft.heartbeat_rtt", "raft.rtt_millisecond",
	"raft.snapshot_entries", "raft.compaction_overhead",
	"raft.request_timeout", "raft.max_in_mem_log_size",
	"storage.cache_size", "storage.max_open_files", "storage.mem_table_size",
	"storage.max_concurrent_reads", "storage.max_concurrent_writes",
	"storage.l0_compaction_threshold", "storage.sync_writes",
	"storage.compression_type", "cache.write_through",
	"security.authorization",
}

// configKeyFault says what is wrong with a quicbaas.yaml example, or nil: a
// key config.Config lacks, a value of the wrong type, or an inert key.
func configKeyFault(block string) error {
	v := viper.New()
	v.SetConfigType("yaml")
	if err := v.ReadConfig(strings.NewReader(block)); err != nil {
		return fmt.Errorf("read example: %w", err)
	}
	if err := v.UnmarshalExact(&config.Config{}); err != nil {
		return fmt.Errorf("decode example: %w", err)
	}
	for _, key := range inertKeys {
		if v.IsSet(key) {
			return fmt.Errorf("%s is accepted but the daemon never applies it", key)
		}
	}
	return nil
}

func TestProductionChecklistConfigKeysExist(t *testing.T) {
	checked := 0
	for i, block := range fencedBlocks(readText(t, checklistFile), "yaml") {
		if strings.Contains(block, "scrape_configs:") {
			continue // prometheus.yml
		}
		checked++
		if err := configKeyFault(block); err != nil {
			t.Errorf("yaml block %d: %v\n%s", i+1, err, block)
		}
	}
	require.NotZero(t, checked, "the checklist has no quicbaas.yaml example")
}

func TestConfigKeyFault(t *testing.T) {
	require.NoError(t, configKeyFault("security:\n  require_mtls: true\n"))
	require.Error(t, configKeyFault("security:\n  audit_log_enabled: true\n"), "a key the struct lacks")
	require.Error(t, configKeyFault("security:\n  tls_enabled: true\n"), "a key the loader does not bind")
	require.Error(t, configKeyFault("raft:\n  election_rtt: 10\n"), "a key nothing applies")
}

// commandFault says what is wrong with a quicbaas command line, or nil: an
// unknown command or flag, or arguments the command refuses.
func commandFault(root *cobra.Command, line string) error {
	line, _, _ = strings.Cut(line, " | ")
	line, _, _ = strings.Cut(line, " #")
	words := strings.Fields(line)
	if len(words) < 2 {
		return errors.New("no subcommand")
	}
	cmd, rest, err := root.Find(words[1:])
	if err != nil {
		return err
	}
	var args []string
	for i := 0; i < len(rest); i++ {
		if !strings.HasPrefix(rest[i], "-") {
			args = append(args, rest[i])
			continue
		}
		name, _, hasValue := strings.Cut(strings.TrimLeft(rest[i], "-"), "=")
		var flag *pflag.Flag
		if flag = cmd.Flags().Lookup(name); flag == nil {
			flag = cmd.InheritedFlags().Lookup(name)
		}
		if flag == nil {
			return fmt.Errorf("%s has no flag --%s", cmd.CommandPath(), name)
		}
		if !hasValue && flag.NoOptDefVal == "" {
			i++ // the flag's value
		}
	}
	if cmd.HasSubCommands() {
		return fmt.Errorf("%s has no subcommand %v", cmd.CommandPath(), args)
	}
	return cmd.ValidateArgs(args)
}

var inlineCommand = regexp.MustCompile("`(quicbaas [^`]+)`")

func TestProductionChecklistCommandsExist(t *testing.T) {
	doc := readText(t, checklistFile)
	var lines []string
	for _, block := range fencedBlocks(doc, "bash") {
		block = strings.ReplaceAll(block, "\\\n", " ")
		for _, line := range strings.Split(block, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "quicbaas ") {
				lines = append(lines, line)
			}
		}
	}
	for _, m := range inlineCommand.FindAllStringSubmatch(doc, -1) {
		lines = append(lines, m[1])
	}
	require.NotEmpty(t, lines, "the checklist names no quicbaas command")
	for _, line := range lines {
		assert.NoError(t, commandFault(rootCmd, line), "checklist command %q", line)
	}
}

// The commands that give the standalone stack's Prometheus its client exist
// (go-quicbaas#4774).
func TestStandaloneMonitoringCommandsExist(t *testing.T) {
	const inNode = "exec -T quicbaas-standalone quicbaas "
	var checked []string
	for _, block := range fencedBlocks(readText(t, "../../test/integration/README.md"), "bash") {
		for _, line := range strings.Split(block, "\n") {
			_, command, found := strings.Cut(line, inNode)
			if !found {
				continue
			}
			command = strings.TrimSuffix(command, ")")
			checked = append(checked, command)
			assert.NoError(t, commandFault(rootCmd, "quicbaas "+command), "README command %q", command)
		}
	}
	all := strings.Join(checked, "\n")
	require.Contains(t, all, "auth login ")
	require.Contains(t, all, "oauth2 client create ")
}

func TestCommandFault(t *testing.T) {
	require.NoError(t, commandFault(rootCmd, "quicbaas backup verify <backup-id>  # after create"))
	require.Error(t, commandFault(rootCmd, "quicbaas backup create --type full --name daily"), "unknown flag")
	require.Error(t, commandFault(rootCmd, "quicbaas backup verify"), "missing argument")
	require.Error(t, commandFault(rootCmd, "quicbaas backup rotate"), "unknown subcommand")
	require.Error(t, commandFault(rootCmd, "quicbaas nosuch"), "unknown command")
}

// emitted is what the scraped registry of a running node can hold: metric
// names, the field that holds each metric, and the string values the code
// gives the labels of the metric in each field.
type emitted struct {
	names  map[string]bool
	field  map[string]string
	values map[string]map[string]bool
}

// daemonMetrics reads the metrics of the packages a unified node wires onto
// the scraped registry (pkg/util/metrics): the service facade and the backup
// manager. pkg/metrics has its own registry, which no route serves, and the
// REST and gRPC middleware counters belong to listeners a node does not start.
// The Go and process collectors come from the registry itself.
func daemonMetrics(t *testing.T) emitted {
	t.Helper()
	out := emitted{names: map[string]bool{}, field: map[string]string{}, values: map[string]map[string]bool{}}
	families, err := metrics.Registry().Gather()
	require.NoError(t, err)
	for _, f := range families {
		if strings.HasPrefix(f.GetName(), "go_") || strings.HasPrefix(f.GetName(), "process_") {
			out.names[f.GetName()] = true
		}
	}
	for _, dir := range []string{"../../pkg/service", "../../pkg/backup"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		require.NoError(t, err)
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
			require.NoError(t, err)
			ast.Inspect(parsed, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.KeyValueExpr: // field: metrics.New*(options, ...)
					out.addMetric(dir, n)
				case *ast.CallExpr: // x.metrics.field.With("value", ...)
					out.addValues(dir, n)
				}
				return true
			})
		}
	}
	return out
}

// addMetric records the metric a "field: metrics.New*(options)" pair registers.
func (e emitted) addMetric(dir string, pair *ast.KeyValueExpr) {
	field, ok := pair.Key.(*ast.Ident)
	if !ok {
		return
	}
	call, ok := pair.Value.(*ast.CallExpr)
	if !ok || len(call.Args) == 0 {
		return
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "metrics" {
		return
	}
	options, ok := call.Args[0].(*ast.CompositeLit)
	if !ok {
		return
	}
	part := map[string]string{}
	for _, elt := range options.Elts {
		if kv, ok := elt.(*ast.KeyValueExpr); ok {
			if key, ok := kv.Key.(*ast.Ident); ok {
				part[key.Name], _ = stringLit(kv.Value)
			}
		}
	}
	name := part["Namespace"] + "_" + part["Subsystem"] + "_" + part["Name"]
	names := []string{name}
	if strings.HasPrefix(sel.Sel.Name, "NewHistogram") {
		names = []string{name + "_bucket", name + "_sum", name + "_count"}
	}
	for _, n := range names {
		e.names[n] = true
		e.field[n] = dir + "." + field.Name
	}
}

// addValues records the literal label values of a field.With(values...) call.
func (e emitted) addValues(dir string, call *ast.CallExpr) {
	with, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || with.Sel.Name != "With" {
		return
	}
	field, ok := with.X.(*ast.SelectorExpr)
	if !ok {
		return
	}
	key := dir + "." + field.Sel.Name
	if e.values[key] == nil {
		e.values[key] = map[string]bool{}
	}
	for _, arg := range call.Args {
		if s, ok := stringLit(arg); ok {
			e.values[key][s] = true
		}
	}
}

func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

var (
	// metricName matches a metric and, when it has one, its label selector.
	metricName = regexp.MustCompile(`\b((?:quicbaas|go|process|node)_[a-z0-9_]*[a-z0-9])\b(\{[^}]*\})?`)
	labelValue = regexp.MustCompile(`\b(operation|status|error_type|level)=~?"([^"]+)"`)
)

// metricFaults lists the metrics in text that e lacks, and the label values
// their emitters never give them. node_* metrics are Prometheus
// node_exporter's, not a node's own. It also returns the number of quicbaas
// metrics it looked at.
func (e emitted) metricFaults(text string) (faults []string, checked int) {
	for _, m := range metricName.FindAllStringSubmatch(text, -1) {
		name, selector := m[1], m[2]
		if strings.HasPrefix(name, "quicbaas_") {
			checked++
		}
		if strings.HasPrefix(name, "node_") {
			continue
		}
		if !e.names[name] {
			faults = append(faults, name)
			continue
		}
		for _, label := range labelValue.FindAllStringSubmatch(selector, -1) {
			for _, value := range strings.Split(label[2], "|") {
				if !e.values[e.field[name]][value] {
					faults = append(faults, name+" "+label[1]+"="+value)
				}
			}
		}
	}
	return faults, checked
}

var (
	alertGroup = regexp.MustCompile(`(?m)^\s*- name: .*$`)
	inlineCode = regexp.MustCompile("`[^`\n]+`")
	alertName  = regexp.MustCompile(`(?m)^\s*- alert: (\w+)$`)
)

func TestChecklistAndAlertMetricsAreEmitted(t *testing.T) {
	e := daemonMetrics(t)
	doc := readText(t, checklistFile)
	texts := map[string]string{
		checklistFile: strings.Join(inlineCode.FindAllString(doc, -1), "\n"),
		alertsFile:    alertGroup.ReplaceAllString(readText(t, alertsFile), ""),
	}
	for file, text := range texts {
		faults, checked := e.metricFaults(text)
		assert.NotZero(t, checked, "%s names no quicbaas metric", file)
		for _, fault := range faults {
			t.Errorf("%s: a running node does not emit %s", file, fault)
		}
	}
	assert.Contains(t, doc, "node_exporter", "the checklist does not say where node_* metrics come from")

	// The checklist's alert tables name every rule of the file.
	alerts := alertName.FindAllStringSubmatch(readText(t, alertsFile), -1)
	assert.NotEmpty(t, alerts, "the alert file has no rule")
	for _, alert := range alerts {
		assert.Contains(t, doc, alert[1], "the checklist does not list alert %s", alert[1])
	}
}

func TestMetricFaults(t *testing.T) {
	e := daemonMetrics(t)
	faults, checked := e.metricFaults(`quicbaas_service_requests_total{operation="Get",status="error"} go_goroutines ` +
		`node_memory_MemTotal_bytes quicbaas_raft_leader_id ` +
		`quicbaas_service_request_duration_seconds_bucket{operation="get"} go_nosuch`)
	assert.Equal(t, 3, checked)
	assert.Equal(t, []string{
		"quicbaas_raft_leader_id",
		"quicbaas_service_request_duration_seconds_bucket operation=get",
		"go_nosuch",
	}, faults)
}

func readText(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(raw)
}
