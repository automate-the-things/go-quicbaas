//go:build rest

package rest

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// prometheusAlertsFile holds the alert rules the stacks load.
const prometheusAlertsFile = "../../../deployments/prometheus/alerts.yml"

// prometheusStacks pairs each Prometheus configuration with the compose file
// that mounts it (go-quicbaas#4774).
var prometheusStacks = []struct{ config, compose string }{
	{"../../../deployments/prometheus/prometheus.yml", "../../../docker-compose.yml"},
	{"../../../deployments/prometheus/prometheus-standalone.yml", "../../../test/integration/docker-compose.standalone.yml"},
}

// prometheusConfig is the part of a Prometheus configuration the checks read.
type prometheusConfig struct {
	RuleFiles     []string `yaml:"rule_files"`
	ScrapeConfigs []struct {
		JobName     string `yaml:"job_name"`
		Scheme      string `yaml:"scheme"`
		MetricsPath string `yaml:"metrics_path"`
		TLSConfig   struct {
			CAFile             string `yaml:"ca_file"`
			InsecureSkipVerify bool   `yaml:"insecure_skip_verify"`
		} `yaml:"tls_config"`
		StaticConfigs []struct {
			Targets []string          `yaml:"targets"`
			Labels  map[string]string `yaml:"labels"`
		} `yaml:"static_configs"`
	} `yaml:"scrape_configs"`
}

// composeStack is the part of a compose file the checks read.
type composeStack struct {
	Services map[string]struct {
		Volumes []string `yaml:"volumes"`
	} `yaml:"services"`
}

// alertJobSelector matches the job an alert expression selects.
var alertJobSelector = regexp.MustCompile(`\bjob="([^"]+)"`)

// alertJobs returns the distinct job names the rules in alerts select.
func alertJobs(alerts string) []string {
	var jobs []string
	for _, m := range alertJobSelector.FindAllStringSubmatch(alerts, -1) {
		if !slices.Contains(jobs, m[1]) {
			jobs = append(jobs, m[1])
		}
	}
	return jobs
}

// prometheusConfigProblems compares a Prometheus configuration with the served
// GET routes, the jobs the alert rules select, and the nodes of its stack.
func prometheusConfigProblems(cfg prometheusConfig, served map[string]struct{}, jobs, nodes []string) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	var scraped, targets []string
	for _, sc := range cfg.ScrapeConfigs {
		if sc.JobName == "prometheus" {
			continue // Prometheus's own metrics
		}
		scraped = append(scraped, sc.JobName)
		if !slices.Contains(jobs, sc.JobName) {
			add("job %q: no alert rule selects it", sc.JobName)
		}
		if _, ok := served[sc.MetricsPath]; !ok || !strings.Contains(sc.MetricsPath, "metrics") {
			add("job %q: metrics_path %q is not a served metrics route", sc.JobName, sc.MetricsPath)
		}
		if sc.Scheme != "https" {
			add("job %q: scheme %q, want https", sc.JobName, sc.Scheme)
		}
		if sc.TLSConfig.CAFile == "" || sc.TLSConfig.InsecureSkipVerify {
			add("job %q: tls_config does not verify nodes against a ca_file", sc.JobName)
		}
		for _, static := range sc.StaticConfigs {
			targets = append(targets, static.Targets...)
			for _, label := range []string{"node", "mode", "instance"} {
				if static.Labels[label] == "" {
					add("job %q: targets %v have no label %q", sc.JobName, static.Targets, label)
				}
			}
		}
	}
	for _, job := range jobs {
		if !slices.Contains(scraped, job) {
			add("the alert rules select job %q, which is not scraped", job)
		}
	}
	slices.Sort(targets)
	want := make([]string, 0, len(nodes))
	for _, node := range nodes {
		want = append(want, node+":8080")
	}
	slices.Sort(want)
	if !slices.Equal(targets, want) {
		add("targets %v, want the nodes of the stack %v", targets, want)
	}
	return problems
}

// readYAML decodes file into out.
func readYAML(t *testing.T, file string, out any) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	if err := yaml.Unmarshal(raw, out); err != nil {
		t.Fatalf("parse %s: %v", file, err)
	}
}

// bindSource returns the file that service volumes mount at target, resolved
// from the folder of the compose file as Compose does, or "".
func bindSource(composeFile string, volumes []string, target string) string {
	for _, volume := range volumes {
		parts := strings.Split(volume, ":")
		if len(parts) >= 2 && parts[1] == target && strings.HasPrefix(parts[0], ".") {
			return filepath.Join(filepath.Dir(composeFile), parts[0])
		}
	}
	return ""
}

// Each stack's Prometheus scrapes the nodes of the stack where they serve
// metrics, under the job name the alert rules select.
func TestPrometheusConfig_ScrapesWhatNodesServe(t *testing.T) {
	alerts, err := os.ReadFile(prometheusAlertsFile)
	if err != nil {
		t.Fatalf("read %s: %v", prometheusAlertsFile, err)
	}
	jobs := alertJobs(string(alerts))
	if len(jobs) == 0 {
		t.Fatalf("%s selects no job", prometheusAlertsFile)
	}
	served := servedGETPaths()
	for _, stack := range prometheusStacks {
		var cfg prometheusConfig
		readYAML(t, stack.config, &cfg)
		var compose composeStack
		readYAML(t, stack.compose, &compose)
		var nodes []string
		for name := range compose.Services {
			if strings.HasPrefix(name, "quicbaas-") {
				nodes = append(nodes, name)
			}
		}
		if len(nodes) == 0 {
			t.Fatalf("%s has no quicbaas node", stack.compose)
		}
		for _, problem := range prometheusConfigProblems(cfg, served, jobs, nodes) {
			t.Errorf("%s: %s", stack.config, problem)
		}
	}
}

// Each stack mounts its Prometheus configuration and the alert rules that
// configuration loads, from files that exist.
func TestPrometheusConfig_ComposeMountsExist(t *testing.T) {
	for _, stack := range prometheusStacks {
		var cfg prometheusConfig
		readYAML(t, stack.config, &cfg)
		var compose composeStack
		readYAML(t, stack.compose, &compose)
		volumes := compose.Services["prometheus"].Volumes

		want := map[string]string{"/etc/prometheus/prometheus.yml": stack.config}
		if len(cfg.RuleFiles) == 0 {
			t.Errorf("%s loads no alert rules", stack.config)
		}
		for _, rules := range cfg.RuleFiles {
			want[path.Join("/etc/prometheus", rules)] = prometheusAlertsFile
		}
		for target, file := range want {
			if got := bindSource(stack.compose, volumes, target); got != filepath.Clean(file) {
				t.Errorf("%s mounts %q at %s, want %s", stack.compose, got, target, filepath.Clean(file))
			}
		}
	}
}

func TestPrometheusConfig_ProblemsNamesEachFault(t *testing.T) {
	const good = `
scrape_configs:
  - job_name: quicbaas
    scheme: https
    metrics_path: /api/v1/metrics/
    tls_config: {ca_file: /etc/prometheus/ca.crt}
    static_configs:
      - targets: ['quicbaas-node1:8080']
        labels: {node: node1, mode: cluster, instance: quicbaas-node1}
`
	cases := map[string]struct {
		old, new string
		want     string
	}{
		"good":          {"", "", ""},
		"path":          {"/api/v1/metrics/", "/v1/metrics/", "not a served metrics route"},
		"scheme":        {"scheme: https", "scheme: http", "want https"},
		"no CA":         {"{ca_file: /etc/prometheus/ca.crt}", "{}", "does not verify"},
		"no check":      {"ca.crt}", "ca.crt, insecure_skip_verify: true}", "does not verify"},
		"job":           {"job_name: quicbaas", "job_name: quicbaas-node1", "which is not scraped"},
		"missing label": {"mode: cluster, ", "", `no label "mode"`},
		"other host":    {"quicbaas-node1:8080", "quicbaas-node9:8080", "want the nodes of the stack"},
	}
	served := servedGETPaths()
	for name, tc := range cases {
		text := good
		if tc.old != "" {
			text = strings.Replace(good, tc.old, tc.new, 1)
		}
		var cfg prometheusConfig
		if err := yaml.Unmarshal([]byte(text), &cfg); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := strings.Join(prometheusConfigProblems(cfg, served, []string{"quicbaas"}, []string{"quicbaas-node1"}), "\n")
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: problems = %q, want %q", name, got, tc.want)
		}
	}
}
