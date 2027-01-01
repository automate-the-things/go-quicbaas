package buildgates

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// The Kubernetes deployment of SPEC row `deployment` (go-quicbaas#1696):
// deployments/kubernetes is a kustomization of a 3-node Raft cluster. These
// tests hold the properties the row's acceptance names: every node runs one
// go-quicbaas tag, the three replicas can form a group, and the cluster
// keeps a quorum through the loss of one node.

var kubernetesDir = filepath.Join(repoRoot, "deployments", "kubernetes")

const quicbaasdImage = "ghcr.io/automate-the-things/go-quicbaas/quicbaasd"

// testTrustDomain stands in for the operator's SPIFFE trust domain.
const testTrustDomain = "quicbaas.example.test"

// k8sObject is one decoded manifest document.
type k8sObject map[string]any

func (o k8sObject) kind() string { s, _ := o["kind"].(string); return s }

func (o k8sObject) name() string {
	s, _ := dig(o, "metadata", "name").(string)
	return s
}

// dig walks nested maps and lists: a string key indexes a map, an int a list.
func dig(v any, path ...any) any {
	for _, p := range path {
		switch key := p.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				if o, isObj := v.(k8sObject); isObj {
					m, ok = map[string]any(o), true
				}
			}
			if !ok {
				return nil
			}
			v = m[key]
		case int:
			l, ok := v.([]any)
			if !ok || key >= len(l) {
				return nil
			}
			v = l[key]
		}
	}
	return v
}

func decodeManifests(t *testing.T, raw []byte) []k8sObject {
	t.Helper()
	var objs []k8sObject
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	for {
		var obj map[string]any
		err := dec.Decode(&obj)
		if errors.Is(err, io.EOF) {
			return objs
		}
		if err != nil {
			t.Fatalf("decode manifest: %v", err)
		}
		if obj != nil {
			objs = append(objs, k8sObject(obj))
		}
	}
}

// kubernetesManifests returns the kustomization and every object of the
// resources it lists, read from disk.
func kubernetesManifests(t *testing.T) (k8sObject, []k8sObject) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(kubernetesDir, "kustomization.yaml"))
	if err != nil {
		t.Fatalf("read kustomization: %v", err)
	}
	kust := decodeManifests(t, raw)
	if len(kust) != 1 {
		t.Fatalf("kustomization.yaml holds %d documents, want 1", len(kust))
	}
	resources, _ := kust[0]["resources"].([]any)
	if len(resources) == 0 {
		t.Fatal("kustomization.yaml lists no resources")
	}
	var objs []k8sObject
	for _, r := range resources {
		file, _ := r.(string)
		raw, err := os.ReadFile(filepath.Join(kubernetesDir, file))
		if err != nil {
			t.Fatalf("kustomization resource %q: %v", file, err)
		}
		objs = append(objs, decodeManifests(t, raw)...)
	}
	return kust[0], objs
}

func findObject(t *testing.T, objs []k8sObject, kind, name string) k8sObject {
	t.Helper()
	for _, o := range objs {
		if o.kind() == kind && o.name() == name {
			return o
		}
	}
	t.Fatalf("no %s %q in deployments/kubernetes", kind, name)
	return nil
}

func quicbaasdContainer(t *testing.T, sts k8sObject) map[string]any {
	t.Helper()
	containers, _ := dig(sts, "spec", "template", "spec", "containers").([]any)
	if len(containers) != 1 {
		t.Fatalf("StatefulSet has %d containers, want 1", len(containers))
	}
	c, _ := containers[0].(map[string]any)
	return c
}

// unsetReleaseTag is the placeholder the kustomization ships: it names no
// image, so an apply before the operator chooses a release fails visibly.
const unsetReleaseTag = "set-a-release-that-serves-rest"

// restlessReleases were built from a Dockerfile whose default BUILD_TAGS
// lacked `rest`: their images register no REST routes, so no probe passes.
var restlessReleases = []string{"0.16.0-alpha", "0.16.1-alpha"}

// imageTagProblems reports why the kustomization does not pin quicbaasd to
// one release tag that can pass the REST probes.
func imageTagProblems(kust k8sObject) []string {
	var problems []string
	images, _ := kust["images"].([]any)
	pinned := 0
	for _, img := range images {
		if dig(img, "name") != quicbaasdImage {
			continue
		}
		pinned++
		tag, _ := dig(img, "newTag").(string)
		switch {
		case tag == "" || tag == "latest":
			problems = append(problems, "quicbaasd image tag "+tag+" is not a release tag")
		case slices.Contains(restlessReleases, tag):
			problems = append(problems, "release "+tag+" registers no REST routes; its pods never pass a probe")
		}
	}
	if pinned != 1 {
		problems = append(problems, fmt.Sprintf("kustomization pins the quicbaasd image %d times, want exactly once", pinned))
	}
	return problems
}

func TestKubernetesEveryNodeRunsTheOneReleaseTag(t *testing.T) {
	kust, objs := kubernetesManifests(t)
	for _, p := range imageTagProblems(kust) {
		t.Error(p)
	}

	// The tag lives in the kustomization alone: an image reference that
	// carries its own tag or digest would escape the pin.
	for _, o := range objs {
		for _, field := range []string{"initContainers", "containers"} {
			containers, _ := dig(o, "spec", "template", "spec", field).([]any)
			for _, c := range containers {
				image, _ := dig(c, "image").(string)
				if image != quicbaasdImage {
					t.Errorf("%s %s: %s image %q, want the untagged %q the kustomization pins",
						o.kind(), o.name(), field, image, quicbaasdImage)
				}
			}
		}
	}
}

func TestImageTagProblemsRejectsLatestAndRestlessReleases(t *testing.T) {
	for tag, want := range map[string]int{
		"latest":        1,
		"0.16.0-alpha":  1,
		"0.16.1-alpha":  1,
		"0.17.0-alpha":  0,
		unsetReleaseTag: 0,
	} {
		kust := k8sObject{"images": []any{map[string]any{"name": quicbaasdImage, "newTag": tag}}}
		if got := len(imageTagProblems(kust)); got != want {
			t.Errorf("tag %q: %d problems, want %d", tag, got, want)
		}
	}
	if len(imageTagProblems(k8sObject{})) == 0 {
		t.Error("an unpinned image reports no problem")
	}
}

func TestKubernetesThreeNodeRaftClusterForms(t *testing.T) {
	_, objs := kubernetesManifests(t)
	sts := findObject(t, objs, "StatefulSet", "quicbaas")

	if r, _ := dig(sts, "spec", "replicas").(int); r != 3 {
		t.Errorf("replicas = %v, want 3", dig(sts, "spec", "replicas"))
	}
	// The three bootstrap members must start together: OrderedReady waits
	// for quicbaas-0 to be ready, which it never is without a quorum.
	if p := dig(sts, "spec", "podManagementPolicy"); p != "Parallel" {
		t.Errorf("podManagementPolicy = %v, want Parallel", p)
	}

	serviceName, _ := dig(sts, "spec", "serviceName").(string)
	headless := findObject(t, objs, "Service", serviceName)
	if dig(headless, "spec", "clusterIP") != "None" {
		t.Errorf("Service %s is not headless", serviceName)
	}
	if dig(headless, "spec", "publishNotReadyAddresses") != true {
		t.Errorf("Service %s does not publish unready pods: peers cannot resolve one another before the group forms", serviceName)
	}

	c := quicbaasdContainer(t, sts)
	script, _ := dig(c, "command", 2).(string)
	for _, want := range []string{
		"QUICBAAS_RAFT_NODE_ID=",
		"QUICBAAS_RAFT_RAFT_ADDRESS=",
		"QUICBAAS_RAFT_JOIN_ADDRESSES=",
		"QUICBAAS_RAFT_MEMBER_IDENTITIES=",
		"member-identities",
		"for i in 0 1 2",
		"." + serviceName + ".",
		"quicbaasd node --config /etc/quicbaas/quicbaas.yaml",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("start command lacks %q", want)
		}
	}

	// No seal credential reaches the node (docs/SPEC.md, node-package): it
	// starts under seal.strategy auto, unsealed by its TPM or over the API, so
	// the container carries no seal variable, from a Secret or a literal.
	env, _ := dig(c, "env").([]any)
	for _, e := range env {
		if name, _ := dig(e, "name").(string); strings.HasPrefix(name, "QUICBAAS_SEAL_") {
			t.Errorf("container sets seal variable %s; a node reads no seal credential", name)
		}
	}
}

// runStartCommand runs the StatefulSet's start command as pod podName with
// the raft-tls Secret mounted from tlsDir and trustDomain as the operator's
// SPIFFE trust domain (unset when empty), and returns the environment it
// hands to quicbaasd (the exec is replaced by env).
func runStartCommand(t *testing.T, podName, tlsDir, trustDomain string, extraEnv ...string) (map[string]string, string, error) {
	t.Helper()
	_, objs := kubernetesManifests(t)
	sts := findObject(t, objs, "StatefulSet", "quicbaas")
	script, _ := dig(quicbaasdContainer(t, sts), "command", 2).(string)

	const tlsLine = "tls=/etc/quicbaas/raft-tls\n"
	const execLine = "exec /usr/local/bin/quicbaasd node --config /etc/quicbaas/quicbaas.yaml"
	if !strings.Contains(script, tlsLine) || !strings.Contains(script, execLine) {
		t.Fatalf("start command no longer has %q and %q", tlsLine, execLine)
	}
	script = strings.Replace(script, tlsLine, "tls="+tlsDir+"\n", 1)
	script = strings.Replace(script, execLine, "exec env", 1)

	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"POD_NAME=" + podName,
		"POD_NAMESPACE=quicbaas",
		"POD_IP=10.0.0.2",
	}
	if trustDomain != "" {
		cmd.Env = append(cmd.Env, "QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN="+trustDomain)
	}
	cmd.Env = append(cmd.Env, extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	env := map[string]string{}
	for _, line := range strings.Split(stdout.String(), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			env[k] = v
		}
	}
	return env, stderr.String(), err
}

func TestKubernetesStartCommandSuppliesTheFoundersIdentities(t *testing.T) {
	const (
		hex1 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		hex2 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		hex3 = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
		id1  = "1=spki:" + hex1
		id2  = "2=spki:" + hex2
		id3  = "3=spki:" + hex3
	)
	writeIDs := func(t *testing.T, body string) string {
		dir := t.TempDir()
		if body != "" {
			if err := os.WriteFile(filepath.Join(dir, "member-identities"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}

	t.Run("each replica gets the other two founders", func(t *testing.T) {
		dir := writeIDs(t, id1+","+id2+","+id3+"\n")
		for pod, want := range map[string]string{
			"quicbaas-0": id2 + "," + id3,
			"quicbaas-1": id1 + "," + id3,
			"quicbaas-2": id1 + "," + id2,
		} {
			env, stderr, err := runStartCommand(t, pod, dir, testTrustDomain)
			if err != nil {
				t.Fatalf("%s: start command failed: %v\n%s", pod, err, stderr)
			}
			if got := env["QUICBAAS_RAFT_MEMBER_IDENTITIES"]; got != want {
				t.Errorf("%s: QUICBAAS_RAFT_MEMBER_IDENTITIES = %q, want %q", pod, got, want)
			}
		}
	})

	t.Run("replica 1 exports its node and peers", func(t *testing.T) {
		const peer = ".quicbaas-raft.quicbaas.svc.cluster.local:63000"
		env, stderr, err := runStartCommand(t, "quicbaas-1", writeIDs(t, id1+"\n"+id2+"\n"+id3+"\n"), testTrustDomain)
		if err != nil {
			t.Fatalf("start command failed: %v\n%s", err, stderr)
		}
		for k, want := range map[string]string{
			"QUICBAAS_RAFT_NODE_ID":           "2",
			"QUICBAAS_RAFT_RAFT_ADDRESS":      "quicbaas-1" + peer,
			"QUICBAAS_RAFT_LISTEN_HOST":       "10.0.0.2",
			"QUICBAAS_RAFT_JOIN_ADDRESSES":    "1=quicbaas-0" + peer + ",2=quicbaas-1" + peer + ",3=quicbaas-2" + peer,
			"QUICBAAS_RAFT_MEMBER_IDENTITIES": id1 + "," + id3,
		} {
			if got := env[k]; got != want {
				t.Errorf("%s = %q, want %q", k, got, want)
			}
		}
		// The ConfigMap names the fixed paths the raft-key init container
		// fills; the start command must not point anywhere else.
		for _, k := range []string{"QUICBAAS_RAFT_TLS_CERT_FILE", "QUICBAAS_RAFT_TLS_KEY_FILE"} {
			if v, ok := env[k]; ok {
				t.Errorf("start command exports %s=%q; the ConfigMap names the pod's own pair", k, v)
			}
		}
	})

	t.Run("replica 1 uses the operator's cluster domain", func(t *testing.T) {
		const peer = ".quicbaas-raft.quicbaas.svc.corp.example:63000"
		env, stderr, err := runStartCommand(t, "quicbaas-1", writeIDs(t, id1+","+id2+","+id3), testTrustDomain,
			"QUICBAAS_CLUSTER_DOMAIN=corp.example")
		if err != nil {
			t.Fatalf("start command failed: %v\n%s", err, stderr)
		}
		if got, want := env["QUICBAAS_RAFT_RAFT_ADDRESS"], "quicbaas-1"+peer; got != want {
			t.Errorf("QUICBAAS_RAFT_RAFT_ADDRESS = %q, want %q", got, want)
		}
		if got, want := env["QUICBAAS_RAFT_JOIN_ADDRESSES"], "1=quicbaas-0"+peer+",2=quicbaas-1"+peer+",3=quicbaas-2"+peer; got != want {
			t.Errorf("QUICBAAS_RAFT_JOIN_ADDRESSES = %q, want %q", got, want)
		}
	})

	t.Run("refuses to start: a cluster domain that is not a DNS domain", func(t *testing.T) {
		_, stderr, err := runStartCommand(t, "quicbaas-1", writeIDs(t, id1+","+id2+","+id3), testTrustDomain,
			"QUICBAAS_CLUSTER_DOMAIN=corp.example/evil")
		if err == nil {
			t.Fatal("start command accepted a cluster domain with '/'; want a refusal before quicbaasd starts")
		}
		if !strings.Contains(stderr, "cluster-domain") {
			t.Errorf("stderr = %q, want it to name cluster-domain", stderr)
		}
	})

	t.Run("refuses to start: no trust domain", func(t *testing.T) {
		_, stderr, err := runStartCommand(t, "quicbaas-1", writeIDs(t, id1+","+id2+","+id3), "")
		if err == nil {
			t.Fatal("start command succeeded without a trust domain; want a refusal before quicbaasd starts")
		}
		if !strings.Contains(stderr, "spiffe-trust-domain") {
			t.Errorf("stderr = %q, want it to name spiffe-trust-domain", stderr)
		}
	})

	for _, tc := range []struct{ name, body, wantErr string }{
		{"no member-identities key", "", "no member-identities key"},
		{"a founder is missing", id1 + "," + id2, "no identity for Raft node 3"},
		{"a malformed entry", id1 + ",3=" + hex3, "is not <1-3>=spki:<64 hex digits>"},
		{"a digest with a non-hex digit", id1 + ",3=spki:xyz" + hex3[3:], "is not <1-3>=spki:<64 hex digits>"},
		{"a short digest", id1 + ",3=spki:" + hex3[1:], "is not <1-3>=spki:<64 hex digits>"},
		{"an uppercase digest", id1 + ",3=spki:" + strings.ToUpper(hex3), "is not <1-3>=spki:<64 hex digits>"},
	} {
		t.Run("refuses to start: "+tc.name, func(t *testing.T) {
			_, stderr, err := runStartCommand(t, "quicbaas-1", writeIDs(t, tc.body), testTrustDomain)
			if err == nil {
				t.Fatal("start command succeeded; want a refusal before quicbaasd starts")
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr = %q, want it to name %q", stderr, tc.wantErr)
			}
		})
	}
}

func TestKubernetesClusterSurvivesTheLossOfOneNode(t *testing.T) {
	_, objs := kubernetesManifests(t)
	sts := findObject(t, objs, "StatefulSet", "quicbaas")

	terms, _ := dig(sts, "spec", "template", "spec", "affinity", "podAntiAffinity",
		"requiredDuringSchedulingIgnoredDuringExecution").([]any)
	spread := false
	for _, term := range terms {
		if dig(term, "topologyKey") == "kubernetes.io/hostname" {
			spread = true
		}
	}
	if !spread {
		t.Error("replicas are not required onto distinct nodes: one node failure could take a quorum")
	}

	pdb := findObject(t, objs, "PodDisruptionBudget", "quicbaas")
	if m, _ := dig(pdb, "spec", "minAvailable").(int); m != 2 {
		t.Errorf("PodDisruptionBudget minAvailable = %v, want 2 (a quorum of 3)", dig(pdb, "spec", "minAvailable"))
	}

	if dig(sts, "spec", "volumeClaimTemplates", 0, "metadata", "name") != "data" {
		t.Error("StatefulSet has no per-replica data claim: a replaced pod would rejoin empty")
	}
}

// TestKubernetesUpgradesGoThroughTheDisruptionBudget holds upgrades to the
// PodDisruptionBudget: a StatefulSet RollingUpdate deletes pods directly,
// which the PDB does not gate, so the StatefulSet updates OnDelete and the
// guide rolls the pods with rolling-upgrade.sh.
func TestKubernetesUpgradesGoThroughTheDisruptionBudget(t *testing.T) {
	_, objs := kubernetesManifests(t)
	sts := findObject(t, objs, "StatefulSet", "quicbaas")
	if s := dig(sts, "spec", "updateStrategy", "type"); s != "OnDelete" {
		t.Errorf("updateStrategy = %v, want OnDelete: a RollingUpdate deletes pods directly, bypassing the PodDisruptionBudget", s)
	}

	data, err := os.ReadFile(filepath.Join(repoRoot, "docs", "deployment", "kubernetes.md"))
	if err != nil {
		t.Fatalf("read kubernetes guide: %v", err)
	}
	guide := string(data)
	for _, want := range []string{"## Upgrades", "rolling-upgrade.sh", "OnDelete", "observedGeneration"} {
		if !strings.Contains(guide, want) {
			t.Errorf("kubernetes guide lacks %q", want)
		}
	}
	if strings.Contains(guide, "holds the quorum throughout") {
		t.Error("kubernetes guide says the PDB holds the quorum through an automatic rollout")
	}

	info, err := os.Stat(filepath.Join(kubernetesDir, "rolling-upgrade.sh"))
	if err != nil {
		t.Fatalf("rolling-upgrade.sh: %v", err)
	}
	if info.Mode()&0o111 == 0 {
		t.Errorf("rolling-upgrade.sh mode = %v, want it executable", info.Mode())
	}
}

// TestKubernetesPortsMatchTheNodeConfig holds the container ports, the
// Services and the NetworkPolicy to the ports the shared node config serves.
func TestKubernetesPortsMatchTheNodeConfig(t *testing.T) {
	_, objs := kubernetesManifests(t)
	cm := findObject(t, objs, "ConfigMap", "quicbaas-config")
	nodeYAML, _ := dig(cm, "data", "quicbaas.yaml").(string)
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(nodeYAML), &cfg); err != nil {
		t.Fatalf("ConfigMap quicbaas.yaml: %v", err)
	}
	want := map[string]int{
		"rest": dig(cfg, "server", "rest", "port").(int),
		"grpc": dig(cfg, "server", "grpc", "port").(int),
		"raft": 63000,
	}

	c := quicbaasdContainer(t, findObject(t, objs, "StatefulSet", "quicbaas"))
	ports, _ := dig(c, "ports").([]any)
	got := map[string]int{}
	for _, p := range ports {
		name, _ := dig(p, "name").(string)
		got[name], _ = dig(p, "containerPort").(int)
	}
	for name, port := range want {
		if got[name] != port {
			t.Errorf("container port %s = %d, want %d", name, got[name], port)
		}
	}

	// The node always serves REST over TLS (config.Loader forces
	// security.TLSEnabled), so a plain HTTP probe would fail every pod.
	if dig(c, "readinessProbe", "httpGet", "port") != "rest" {
		t.Error("readinessProbe does not probe the rest port")
	}
	if dig(c, "readinessProbe", "httpGet", "scheme") != "HTTPS" {
		t.Error("readinessProbe probes over HTTP, but the node serves TLS")
	}
	for _, probe := range []string{"startupProbe", "livenessProbe"} {
		target := probeCommandURL(t, c, probe)
		if target.Port() != strconv.Itoa(want["rest"]) {
			t.Errorf("%s asks port %q, want the rest port %d", probe, target.Port(), want["rest"])
		}
		if target.Scheme != "https" {
			t.Errorf("%s probes over %q, but the node serves TLS", probe, target.Scheme)
		}
	}
}

// probeCommand returns the command the kubelet runs in the container for probe.
func probeCommand(t *testing.T, c map[string]any, probe string) []string {
	t.Helper()
	raw, _ := dig(c, probe, "exec", "command").([]any)
	if len(raw) == 0 {
		t.Fatalf("%s runs no command inside the pod: %v", probe, dig(c, probe))
	}
	command := make([]string, 0, len(raw))
	for _, a := range raw {
		arg, ok := a.(string)
		if !ok {
			t.Fatalf("%s: command argument %v is a %T; the API server takes strings alone", probe, a, a)
		}
		command = append(command, arg)
	}
	return command
}

// probeCommandURL returns the URL that probe's command asks, its last argument.
func probeCommandURL(t *testing.T, c map[string]any, probe string) *url.URL {
	t.Helper()
	command := probeCommand(t, c, probe)
	target, err := url.Parse(command[len(command)-1])
	if err != nil {
		t.Fatalf("%s: the last argument is not a URL: %v", probe, err)
	}
	return target
}

// TestKubernetesProbesReachASealedPod holds that a pod waiting for its operator
// is not restarted. A sealed node listens on its loopback address only, which
// the kubelet cannot reach, so the startup and liveness probes run inside the
// pod. Readiness stays with the kubelet: a sealed pod gets no clients.
func TestKubernetesProbesReachASealedPod(t *testing.T) {
	_, objs := kubernetesManifests(t)
	sts := findObject(t, objs, "StatefulSet", "quicbaas")
	c := quicbaasdContainer(t, sts)
	cfg := nodeConfig(t, objs)

	budgets := map[string]time.Duration{}
	for _, probe := range []string{"startupProbe", "livenessProbe"} {
		t.Run(probe, func(t *testing.T) {
			command := probeCommand(t, c, probe)
			for _, other := range []string{"httpGet", "tcpSocket", "grpc"} {
				if dig(c, probe, other) != nil {
					t.Errorf("the kubelet asks %s over the pod's address, where a sealed node does not listen", other)
				}
			}

			// Not localhost: it can resolve to ::1, where nothing listens.
			target := probeCommandURL(t, c, probe)
			if target.Hostname() != "127.0.0.1" || target.Path != "/api/v1/health/live" {
				t.Errorf("asks %s, want /api/v1/health/live on 127.0.0.1", target)
			}

			// The CA is the one the pod mounts for the node, and nothing turns
			// the check of the server's certificate off.
			ca, _ := dig(cfg, "raft", "tls_ca_file").(string)
			if ca == "" || !slices.Contains(command, "SSL_CERT_FILE="+ca) {
				t.Errorf("command %q does not verify the server against the mounted CA %q", command, ca)
			}
			if !slices.Contains(command, "wget") {
				t.Errorf("command %q does not run wget, the HTTPS client the released image holds", command)
			}
			for _, arg := range command {
				if strings.Contains(arg, "no-check-certificate") {
					t.Errorf("command %q does not verify the server's certificate", command)
				}
			}

			// The command gives up by itself before the kubelet cuts it.
			i := slices.Index(command, "-T")
			if i < 0 || i+1 >= len(command) {
				t.Fatalf("command %q sets no time limit with -T", command)
			}
			limit, err := strconv.Atoi(command[i+1])
			if err != nil {
				t.Fatalf("command %q: -T: %v", command, err)
			}
			timeout, _ := dig(c, probe, "timeoutSeconds").(int)
			if limit < 1 || timeout <= limit {
				t.Errorf("timeoutSeconds = %d, want more than the command's own limit of %d s", timeout, limit)
			}

			period, _ := dig(c, probe, "periodSeconds").(int)
			failures, _ := dig(c, probe, "failureThreshold").(int)
			budgets[probe] = time.Duration(period*failures) * time.Second
		})
	}

	// The startup probe passes while the node is sealed, so it no longer covers
	// the full boot that follows the unseal, and nothing listens until that
	// boot is complete. The liveness probe allows for it.
	if boot := 5 * time.Minute; budgets["startupProbe"] < boot || budgets["livenessProbe"] < boot {
		t.Errorf("the probes allow %v without an answer, want at least %v each for the boot", budgets, boot)
	}

	// Each wget leaves its TLS helper process to PID 1, and quicbaasd reaps no
	// process it did not start. The pod's own init does.
	if dig(sts, "spec", "template", "spec", "shareProcessNamespace") != true {
		t.Error("the pod does not set shareProcessNamespace: every probe leaves a zombie under quicbaasd")
	}

	if dig(c, "readinessProbe", "httpGet", "path") != "/api/v1/health/ready" {
		t.Errorf("readinessProbe = %v, want the kubelet to ask /api/v1/health/ready", dig(c, "readinessProbe"))
	}

	// The unseal calls stay off the pod network.
	if host := dig(cfg, "server", "sealed_bind_host"); host != nil {
		t.Errorf("ConfigMap sets server.sealed_bind_host to %v; the sealed window stays on loopback", host)
	}
	env, _ := dig(c, "env").([]any)
	for _, e := range env {
		if dig(e, "name") == "QUICBAAS_SERVER_SEALED_BIND_HOST" {
			t.Error("the container sets QUICBAAS_SERVER_SEALED_BIND_HOST; the sealed window stays on loopback")
		}
	}
}

// The node serves its Unix socket whenever server.unix.socket is set, and the
// pods run with a read-only root filesystem, so the socket's directory must be
// a writable emptyDir mount of the quicbaasd container.
func TestKubernetesUnixSocketIsOnAWritableMount(t *testing.T) {
	_, objs := kubernetesManifests(t)
	cm := findObject(t, objs, "ConfigMap", "quicbaas-config")
	nodeYAML, _ := dig(cm, "data", "quicbaas.yaml").(string)
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(nodeYAML), &cfg); err != nil {
		t.Fatalf("ConfigMap quicbaas.yaml: %v", err)
	}
	socket, _ := dig(cfg, "server", "unix", "socket").(string)
	if socket == "" {
		t.Fatal("ConfigMap sets no server.unix.socket: the default is on the read-only root filesystem")
	}
	dir := filepath.Dir(socket)

	sts := findObject(t, objs, "StatefulSet", "quicbaas")
	c := quicbaasdContainer(t, sts)
	mounts, _ := dig(c, "volumeMounts").([]any)
	volume := ""
	for _, m := range mounts {
		if dig(m, "mountPath") != dir {
			continue
		}
		if ro, _ := dig(m, "readOnly").(bool); ro {
			t.Fatalf("socket directory %s is mounted read-only", dir)
		}
		volume, _ = dig(m, "name").(string)
	}
	if volume == "" {
		t.Fatalf("socket directory %s is not a volumeMount of quicbaasd", dir)
	}

	volumes, _ := dig(sts, "spec", "template", "spec", "volumes").([]any)
	for _, v := range volumes {
		if dig(v, "name") != volume {
			continue
		}
		if _, ok := dig(v, "emptyDir").(map[string]any); !ok {
			t.Errorf("volume %s holding the socket is not an emptyDir", volume)
		}
		return
	}
	t.Errorf("volume %s is not in the pod spec", volume)
}

// TestKubernetesGracePeriodExceedsShutdownTimeout pins that the kubelet waits
// longer than the daemon's drain before it sends SIGKILL, so a stopping
// replica finishes its shutdown instead of being killed mid-drain.
func TestKubernetesGracePeriodExceedsShutdownTimeout(t *testing.T) {
	_, objs := kubernetesManifests(t)
	cfg := nodeConfig(t, objs)
	raw, _ := dig(cfg, "server", "shutdown_timeout").(string)
	if raw == "" {
		t.Fatal("ConfigMap sets no server.shutdown_timeout: the daemon default would silently decide the drain")
	}
	shutdown, err := time.ParseDuration(raw)
	if err != nil {
		t.Fatalf("server.shutdown_timeout %q: %v", raw, err)
	}
	sts := findObject(t, objs, "StatefulSet", "quicbaas")
	grace, ok := dig(sts, "spec", "template", "spec", "terminationGracePeriodSeconds").(int)
	if !ok {
		t.Fatalf("StatefulSet sets no integer terminationGracePeriodSeconds: %v",
			dig(sts, "spec", "template", "spec", "terminationGracePeriodSeconds"))
	}
	if time.Duration(grace)*time.Second <= shutdown {
		t.Errorf("terminationGracePeriodSeconds %d does not exceed server.shutdown_timeout %s", grace, shutdown)
	}
}

// TestKubernetesGuideRenewsRaftCertificatesOnTheirKey holds the guide to the
// renewal procedure: go-quicraft refuses, on restart, a replica whose key
// differs from its committed identity, so a certificate is renewed on the
// existing private key. It also keeps the rekey-and-restart instruction from
// coming back.
func TestKubernetesGuideRenewsRaftCertificatesOnTheirKey(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot, "docs", "deployment", "kubernetes.md"))
	if err != nil {
		t.Fatalf("read kubernetes guide: %v", err)
	}
	guide := string(data)
	for _, want := range []string{
		"## Renewing a Raft certificate",
		"-key quicbaas-",
		"existing private key",
		"renew-raft-cert.sh",
	} {
		if !strings.Contains(guide, want) {
			t.Errorf("kubernetes guide lacks %q", want)
		}
	}
	// A direct pod deletion bypasses the PodDisruptionBudget; the renewal
	// evicts through the Eviction API instead.
	if strings.Contains(guide, "delete pod") {
		t.Error("kubernetes guide deletes a pod directly, bypassing the PodDisruptionBudget")
	}
	for i, line := range strings.Split(guide, "\n") {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "restart") && strings.Contains(line, "Regenerate") &&
			!strings.Contains(lower, "do not") {
			t.Errorf("kubernetes.md:%d tells operators to regenerate and restart: %q", i+1, line)
		}
	}
}

// nodeConfig returns the ConfigMap's quicbaas.yaml, decoded.
func nodeConfig(t *testing.T, objs []k8sObject) map[string]any {
	t.Helper()
	cm := findObject(t, objs, "ConfigMap", "quicbaas-config")
	nodeYAML, _ := dig(cm, "data", "quicbaas.yaml").(string)
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(nodeYAML), &cfg); err != nil {
		t.Fatalf("ConfigMap quicbaas.yaml: %v", err)
	}
	return cfg
}

// TestKubernetesTrustDomainIsTheOperatorsChoice holds that the deployment
// ships no SPIFFE trust domain: it is stamped into every issued certificate,
// so the operator supplies it through ConfigMap quicbaas-identity.
func TestKubernetesTrustDomainIsTheOperatorsChoice(t *testing.T) {
	_, objs := kubernetesManifests(t)
	if td, _ := dig(nodeConfig(t, objs), "iam", "spiffe_trust_domain").(string); td != "" {
		t.Errorf("ConfigMap quicbaas.yaml sets iam.spiffe_trust_domain %q; it is the operator's choice", td)
	}

	c := quicbaasdContainer(t, findObject(t, objs, "StatefulSet", "quicbaas"))
	env, _ := dig(c, "env").([]any)
	found := false
	for _, e := range env {
		if dig(e, "name") != "QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN" {
			continue
		}
		found = true
		if _, ok := dig(e, "value").(string); ok {
			t.Error("QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN has a literal value; it must come from ConfigMap quicbaas-identity")
		}
		if dig(e, "valueFrom", "configMapKeyRef", "name") != "quicbaas-identity" ||
			dig(e, "valueFrom", "configMapKeyRef", "key") != "spiffe-trust-domain" {
			t.Errorf("QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN valueFrom = %v, want configMapKeyRef quicbaas-identity/spiffe-trust-domain",
				dig(e, "valueFrom"))
		}
	}
	if !found {
		t.Error("quicbaasd has no QUICBAAS_IAM_SPIFFE_TRUST_DOMAIN: first boot refuses an empty trust domain")
	}
}

// TestKubernetesOnlyTheReplicasOwnKeyReachesTheDaemon holds that no daemon
// can read another replica's Raft private key: the keys Secret is mounted by
// the init container alone, which hands the daemon its own pair.
func TestKubernetesOnlyTheReplicasOwnKeyReachesTheDaemon(t *testing.T) {
	_, objs := kubernetesManifests(t)
	sts := findObject(t, objs, "StatefulSet", "quicbaas")
	podSpec := dig(sts, "spec", "template", "spec")
	if v, ok := dig(podSpec, "automountServiceAccountToken").(bool); !ok || v {
		t.Error("pod spec does not set automountServiceAccountToken: false")
	}

	cfg := nodeConfig(t, objs)
	for key, want := range map[string]string{
		"tls_cert_file": "/etc/quicbaas/raft-node/tls.crt",
		"tls_key_file":  "/etc/quicbaas/raft-node/tls.key",
	} {
		if got := dig(cfg, "raft", key); got != want {
			t.Errorf("ConfigMap raft.%s = %v, want %s", key, got, want)
		}
	}

	volumes, _ := dig(podSpec, "volumes").([]any)
	keyVolumes := map[string]bool{}
	for _, v := range volumes {
		name, _ := dig(v, "name").(string)
		if dig(v, "secret", "secretName") == "quicbaas-raft-keys" {
			keyVolumes[name] = true
		}
		if name == "raft-node" && dig(v, "emptyDir", "medium") != "Memory" {
			t.Error("volume raft-node is not a memory-backed emptyDir")
		}
	}
	if len(keyVolumes) == 0 {
		t.Fatal("no volume of Secret quicbaas-raft-keys")
	}

	containers, _ := dig(podSpec, "containers").([]any)
	for _, c := range containers {
		mounts, _ := dig(c, "volumeMounts").([]any)
		for _, m := range mounts {
			if name, _ := dig(m, "name").(string); keyVolumes[name] {
				t.Errorf("container %v mounts Secret quicbaas-raft-keys: every replica's key", dig(c, "name"))
			}
		}
	}
	inits, _ := dig(podSpec, "initContainers").([]any)
	mounting := 0
	for _, c := range inits {
		mounts, _ := dig(c, "volumeMounts").([]any)
		for _, m := range mounts {
			if name, _ := dig(m, "name").(string); keyVolumes[name] {
				mounting++
				if ro, _ := dig(m, "readOnly").(bool); !ro {
					t.Errorf("init container %v mounts the keys Secret writable", dig(c, "name"))
				}
			}
		}
	}
	if mounting != 1 {
		t.Errorf("%d init container mounts of Secret quicbaas-raft-keys, want exactly 1", mounting)
	}

	c := quicbaasdContainer(t, sts)
	mounts, _ := dig(c, "volumeMounts").([]any)
	nodeMounted := false
	for _, m := range mounts {
		if dig(m, "name") != "raft-node" {
			continue
		}
		nodeMounted = true
		ro, _ := dig(m, "readOnly").(bool)
		if dig(m, "mountPath") != "/etc/quicbaas/raft-node" || !ro {
			t.Errorf("quicbaasd mounts raft-node at %v (readOnly %v), want /etc/quicbaas/raft-node read-only",
				dig(m, "mountPath"), ro)
		}
	}
	if !nodeMounted {
		t.Error("quicbaasd does not mount raft-node")
	}

	script, _ := dig(c, "command", 2).(string)
	if strings.Contains(script, "QUICBAAS_RAFT_TLS_KEY_FILE") || strings.Contains(script, `.key"`) {
		t.Error("the quicbaasd start command names a Raft key file; the ConfigMap names the pod's own")
	}
}

// runKeyInit runs the raft-key init container's script as pod podName with
// Secret quicbaas-raft-keys mounted from keysDir and the raft-node volume at
// outDir, and returns its stderr.
func runKeyInit(t *testing.T, podName, keysDir, outDir string) (string, error) {
	t.Helper()
	_, objs := kubernetesManifests(t)
	sts := findObject(t, objs, "StatefulSet", "quicbaas")
	script, _ := dig(sts, "spec", "template", "spec", "initContainers", 0, "command", 2).(string)

	const keysLine = "keys=/etc/quicbaas/raft-keys\n"
	const outLine = "out=/etc/quicbaas/raft-node\n"
	if !strings.Contains(script, keysLine) || !strings.Contains(script, outLine) {
		t.Fatalf("raft-key init script no longer has %q and %q", keysLine, outLine)
	}
	script = strings.Replace(script, keysLine, "keys="+keysDir+"\n", 1)
	script = strings.Replace(script, outLine, "out="+outDir+"\n", 1)

	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "POD_NAME=" + podName}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stderr.String(), err
}

func TestKubernetesKeyInitCopiesOnlyTheReplicasOwnPair(t *testing.T) {
	writeKeys := func(t *testing.T, skip string) string {
		dir := t.TempDir()
		for _, pod := range []string{"quicbaas-0", "quicbaas-1", "quicbaas-2"} {
			for _, ext := range []string{".crt", ".key"} {
				if pod+ext == skip {
					continue
				}
				if err := os.WriteFile(filepath.Join(dir, pod+ext), []byte(pod+ext+" content\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		return dir
	}

	t.Run("the replica's own pair, owner-only, idempotent", func(t *testing.T) {
		keys, out := writeKeys(t, ""), t.TempDir()
		for run := 1; run <= 2; run++ {
			if stderr, err := runKeyInit(t, "quicbaas-1", keys, out); err != nil {
				t.Fatalf("run %d: init failed: %v\n%s", run, err, stderr)
			}
		}
		entries, err := os.ReadDir(out)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		if !slices.Equal(names, []string{"tls.crt", "tls.key"}) {
			t.Fatalf("raft-node holds %v, want exactly [tls.crt tls.key]", names)
		}
		for name, want := range map[string]struct {
			src  string
			perm os.FileMode
		}{
			"tls.crt": {"quicbaas-1.crt", 0o444},
			"tls.key": {"quicbaas-1.key", 0o400},
		} {
			got, err := os.ReadFile(filepath.Join(out, name))
			if err != nil {
				t.Fatal(err)
			}
			src, _ := os.ReadFile(filepath.Join(keys, want.src))
			if !bytes.Equal(got, src) {
				t.Errorf("%s = %q, want the content of %s", name, got, want.src)
			}
			info, err := os.Stat(filepath.Join(out, name))
			if err != nil {
				t.Fatal(err)
			}
			if perm := info.Mode().Perm(); perm != want.perm {
				t.Errorf("%s mode = %o, want %o", name, perm, want.perm)
			}
		}
	})

	t.Run("refuses a Secret without the replica's key", func(t *testing.T) {
		out := t.TempDir()
		stderr, err := runKeyInit(t, "quicbaas-1", writeKeys(t, "quicbaas-1.key"), out)
		if err == nil {
			t.Fatal("init succeeded without quicbaas-1.key")
		}
		if !strings.Contains(stderr, "quicbaas-1.key") {
			t.Errorf("stderr = %q, want it to name quicbaas-1.key", stderr)
		}
		if _, err := os.Stat(filepath.Join(out, "tls.key")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("tls.key exists after a refusal (stat: %v)", err)
		}
	})
}

// TestKubernetesRenewRaftCertScript runs deployments/kubernetes/renew-raft-cert.sh
// against fake openssl and kubectl: it stops before any kubectl call when
// the key changed or the replica is unknown, evicts through the Eviction API
// (never a direct delete), and stops when the eviction is refused.
func TestKubernetesRenewRaftCertScript(t *testing.T) {
	for _, tool := range []string{"sha256sum", "mktemp", "/bin/sh"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found: %v", tool, err)
		}
	}
	bin := t.TempDir()
	fakes := map[string]string{
		// The spki of a file is the sha256 of its content.
		"openssl": `#!/bin/sh
if [ "$1" = x509 ]; then
  while [ "$#" -gt 0 ]; do
    if [ "$1" = -in ]; then cat "$2"; exit 0; fi
    shift
  done
  exit 1
fi
cat
`,
		"kubectl": `#!/bin/sh
echo "$*" >> "$KUBECTL_LOG"
case " $* " in
  *" get pod "*)
    if [ -e "$KUBECTL_LOG.evicted" ]; then echo uid-new; else echo uid-old; fi ;;
  *"create --raw"*)
    if [ -n "${KUBECTL_FAIL_EVICT:-}" ]; then
      echo "Cannot evict pod as it would violate the pod's disruption budget." >&2
      exit 1
    fi
    : > "$KUBECTL_LOG.evicted" ;;
  *" get secret "*)
    # The deployed quicbaas-1.crt: the work dir's copy, or another
    # certificate when KUBECTL_DEPLOYED_OTHER is set.
    if [ -n "${KUBECTL_DEPLOYED_OTHER:-}" ]; then
      printf 'another deployed certificate\n' | base64 -w0
    else
      base64 -w0 quicbaas-1.crt
    fi ;;
  *" patch "*) exit 0 ;;
  *" wait "*) exit 0 ;;
esac
`,
	}
	for name, body := range fakes {
		path := filepath.Join(bin, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		// The fakes run from PATH, so they must be executable.
		if out, err := exec.Command("chmod", "u+x", path).CombinedOutput(); err != nil {
			t.Fatalf("chmod %s: %v\n%s", name, err, out)
		}
	}
	// The script runs from its own work directory, so its path is absolute.
	script, err := filepath.Abs(filepath.Join(kubernetesDir, "renew-raft-cert.sh"))
	if err != nil {
		t.Fatal(err)
	}

	run := func(t *testing.T, arg, oldCert string, failEvict bool, env ...string) (string, []string, error) {
		t.Helper()
		work := t.TempDir()
		for _, pod := range []string{"quicbaas-0", "quicbaas-1", "quicbaas-2"} {
			for _, ext := range []string{".crt", ".key"} {
				if err := os.WriteFile(filepath.Join(work, pod+ext), []byte(pod+ext+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := os.Mkdir(filepath.Join(work, "old"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(work, "old", "quicbaas-1.crt"), []byte(oldCert), 0o600); err != nil {
			t.Fatal(err)
		}
		logPath := filepath.Join(t.TempDir(), "kubectl.log")
		cmd := exec.Command("/bin/sh", script, arg)
		cmd.Dir = work
		cmd.Env = []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "KUBECTL_LOG=" + logPath}
		if failEvict {
			cmd.Env = append(cmd.Env, "KUBECTL_FAIL_EVICT=1")
		}
		cmd.Env = append(cmd.Env, env...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		var lines []string
		if raw, rerr := os.ReadFile(logPath); rerr == nil {
			lines = strings.Split(strings.TrimSpace(string(raw)), "\n")
		} else if !errors.Is(rerr, os.ErrNotExist) {
			t.Fatal(rerr)
		}
		return stderr.String(), lines, err
	}

	t.Run("key changed", func(t *testing.T) {
		stderr, lines, err := run(t, "1", "another key\n", false)
		if err == nil {
			t.Fatal("renewal succeeded with a changed key")
		}
		if !strings.Contains(stderr, "different key") {
			t.Errorf("stderr = %q, want it to say the key is different", stderr)
		}
		if lines != nil {
			t.Errorf("kubectl ran before the identity check stopped: %q", lines)
		}
	})

	t.Run("key unchanged", func(t *testing.T) {
		stderr, lines, err := run(t, "1", "quicbaas-1.crt\n", false)
		if err != nil {
			t.Fatalf("renewal failed: %v\n%s", err, stderr)
		}
		want := []string{
			"get secret quicbaas-raft-keys",
			"patch secret quicbaas-raft-keys",
			"get pod quicbaas-1",
			"create --raw /api/v1/namespaces/quicbaas/pods/quicbaas-1/eviction",
			"wait --for=condition=Ready pod/quicbaas-1",
		}
		i := 0
		for _, line := range lines {
			if strings.Contains(line, "delete") {
				t.Errorf("renewal runs %q; a direct delete bypasses the PodDisruptionBudget", line)
			}
			if strings.Contains(line, "quicbaas-0.crt") || strings.Contains(line, "quicbaas-2.crt") {
				t.Errorf("renewal of quicbaas-1 touches another replica's certificate: %q", line)
			}
			if i < len(want) && strings.Contains(line, want[i]) {
				i++
			}
		}
		if i != len(want) {
			t.Errorf("kubectl calls %q lack, in order, %q", lines, want[i])
		}
	})

	t.Run("eviction refused", func(t *testing.T) {
		_, lines, err := run(t, "1", "quicbaas-1.crt\n", true)
		if err == nil {
			t.Fatal("renewal succeeded although the eviction was refused")
		}
		for _, line := range lines {
			if strings.Contains(" "+line+" ", " wait ") {
				t.Errorf("renewal went on after a refused eviction: %q", line)
			}
		}
	})

	t.Run("deployed identity differs", func(t *testing.T) {
		stderr, lines, err := run(t, "1", "quicbaas-1.crt\n", false, "KUBECTL_DEPLOYED_OTHER=1")
		if err == nil {
			t.Fatal("renewal succeeded although the deployed certificate presents another key")
		}
		if !strings.Contains(stderr, "deployed") {
			t.Errorf("stderr = %q, want it to name the deployed certificate", stderr)
		}
		for _, line := range lines {
			if strings.Contains(line, "patch") || strings.Contains(line, "eviction") {
				t.Errorf("renewal went on after the deployed identity check failed: %q", line)
			}
		}
	})

	t.Run("bad replica", func(t *testing.T) {
		_, lines, err := run(t, "3", "quicbaas-1.crt\n", false)
		if err == nil {
			t.Fatal("renewal accepted replica 3")
		}
		if lines != nil {
			t.Errorf("kubectl ran for an unknown replica: %q", lines)
		}
	})
}

// TestKubernetesRollingUpgradeScript runs rolling-upgrade.sh against a fake
// kubectl: it evicts quicbaas-2, -1 and -0 in turn through the Eviction API
// only after all three replicas are ready, stops when another replica is
// unavailable or an eviction is refused, and skips replicas already on the
// update revision. It reads the update revision only once the controller has
// observed the current generation, and fails when a replacement comes back on
// another revision.
func TestKubernetesRollingUpgradeScript(t *testing.T) {
	for _, tool := range []string{"mktemp", "/bin/sh"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found: %v", tool, err)
		}
	}
	bin := t.TempDir()
	fakes := map[string]string{
		// The ready wait ends at once instead of sleeping.
		"sleep": "#!/bin/sh\nexit 0\n",
		"kubectl": `#!/bin/sh
echo "$*" >> "$KUBECTL_LOG"
pod=
for a in "$@"; do
  case "$a" in
    quicbaas-[0-2]) pod="$a" ;;
    */pods/quicbaas-*/eviction) pod="${a#*/pods/}"; pod="${pod%/eviction}" ;;
  esac
done
case " $* " in
  *observedGeneration*)
    # The controller observes generation 2 only after FAKE_LAG reads.
    n="$(cat "$KUBECTL_LOG.gen" 2>/dev/null || echo 0)"
    n=$((n + 1))
    echo "$n" > "$KUBECTL_LOG.gen"
    if [ "$n" -gt "${FAKE_LAG:-0}" ]; then
      : > "$KUBECTL_LOG.reconciled"
      echo 2/2
    else
      echo 2/1
    fi ;;
  *updateRevision*)
    # Until the controller reconciles, the update revision is the old one.
    if [ -e "$KUBECTL_LOG.reconciled" ]; then echo rev-new; else echo rev-old; fi ;;
  *readyReplicas*) echo "${FAKE_READY:-3}" ;;
  *controller-revision-hash*)
    if [ -n "$pod" ] && [ -e "$KUBECTL_LOG.evicted-$pod" ]; then
      echo "${FAKE_REPLACED_REV:-rev-new}"
    else
      case " ${FAKE_UPDATED:-} " in
        *" $pod "*) echo rev-new ;;
        *) echo rev-old ;;
      esac
    fi ;;
  *metadata.uid*)
    if [ -e "$KUBECTL_LOG.evicted-$pod" ]; then echo uid-new; else echo uid-old; fi ;;
  *"create --raw"*)
    if [ "${FAKE_FAIL_EVICT:-}" = "$pod" ]; then
      echo "Cannot evict pod as it would violate the pod's disruption budget." >&2
      exit 1
    fi
    : > "$KUBECTL_LOG.evicted-$pod" ;;
  *" wait "*) exit 0 ;;
esac
`,
	}
	for name, body := range fakes {
		path := filepath.Join(bin, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		// The fakes run from PATH, so they must be executable.
		if out, err := exec.Command("chmod", "u+x", path).CombinedOutput(); err != nil {
			t.Fatalf("chmod %s: %v\n%s", name, err, out)
		}
	}
	// The script runs from its own work directory, so its path is absolute.
	script, err := filepath.Abs(filepath.Join(kubernetesDir, "rolling-upgrade.sh"))
	if err != nil {
		t.Fatal(err)
	}

	run := func(t *testing.T, extraEnv ...string) (string, string, []string, error) {
		t.Helper()
		logPath := filepath.Join(t.TempDir(), "kubectl.log")
		cmd := exec.Command("/bin/sh", script)
		cmd.Dir = t.TempDir()
		cmd.Env = append([]string{
			"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
			"KUBECTL_LOG=" + logPath,
		}, extraEnv...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		var lines []string
		if raw, rerr := os.ReadFile(logPath); rerr == nil {
			lines = strings.Split(strings.TrimSpace(string(raw)), "\n")
		} else if !errors.Is(rerr, os.ErrNotExist) {
			t.Fatal(rerr)
		}
		return stdout.String(), stderr.String(), lines, err
	}
	// ordered checks that want appears in lines as an in-order subsequence.
	ordered := func(t *testing.T, lines, want []string) {
		t.Helper()
		i := 0
		for _, line := range lines {
			if i < len(want) && strings.Contains(line, want[i]) {
				i++
			}
		}
		if i != len(want) {
			t.Errorf("kubectl calls %q lack, in order, %q", lines, want[i])
		}
	}
	absent := func(t *testing.T, lines []string, banned ...string) {
		t.Helper()
		for _, line := range lines {
			for _, b := range banned {
				if strings.Contains(line, b) {
					t.Errorf("kubectl call %q contains %q", line, b)
				}
			}
		}
	}
	const evict = "create --raw /api/v1/namespaces/quicbaas/pods/"

	t.Run("upgrades all three, highest ordinal first", func(t *testing.T) {
		stdout, stderr, lines, err := run(t)
		if err != nil {
			t.Fatalf("upgrade failed: %v\n%s", err, stderr)
		}
		ordered(t, lines, []string{
			"readyReplicas",
			evict + "quicbaas-2/eviction",
			"wait --for=condition=Ready pod/quicbaas-2",
			"readyReplicas",
			evict + "quicbaas-1/eviction",
			"wait --for=condition=Ready pod/quicbaas-1",
			"readyReplicas",
			evict + "quicbaas-0/eviction",
			"wait --for=condition=Ready pod/quicbaas-0",
		})
		// A direct delete, a rollout or a patch bypasses the PodDisruptionBudget.
		absent(t, lines, "delete", "rollout", "patch")
		if !strings.Contains(stdout, "all three replicas run rev-new") {
			t.Errorf("stdout = %q, want it to report all three on rev-new", stdout)
		}
	})

	t.Run("another replica unavailable", func(t *testing.T) {
		_, stderr, lines, err := run(t, "FAKE_READY=2")
		if err == nil {
			t.Fatal("upgrade succeeded with only two replicas ready")
		}
		if !strings.Contains(stderr, "only 2 of 3 replicas are ready") {
			t.Errorf("stderr = %q, want it to say only 2 of 3 replicas are ready", stderr)
		}
		absent(t, lines, "/eviction")
	})

	t.Run("eviction refused", func(t *testing.T) {
		_, _, lines, err := run(t, "FAKE_FAIL_EVICT=quicbaas-1")
		if err == nil {
			t.Fatal("upgrade succeeded although an eviction was refused")
		}
		ordered(t, lines, []string{evict + "quicbaas-2/eviction", evict + "quicbaas-1/eviction"})
		absent(t, lines, "quicbaas-0/eviction", "pod/quicbaas-1")
	})

	t.Run("resumes after a stop", func(t *testing.T) {
		stdout, stderr, lines, err := run(t, "FAKE_UPDATED=quicbaas-2")
		if err != nil {
			t.Fatalf("upgrade failed: %v\n%s", err, stderr)
		}
		absent(t, lines, "quicbaas-2/eviction")
		ordered(t, lines, []string{evict + "quicbaas-1/eviction", evict + "quicbaas-0/eviction"})
		if !strings.Contains(stdout, "quicbaas-2 already runs rev-new") {
			t.Errorf("stdout = %q, want it to skip quicbaas-2", stdout)
		}
	})

	// kubectl apply returns before the controller reconciles; until it
	// does, the update revision is the previous one and every pod matches it.
	t.Run("controller reconciles late", func(t *testing.T) {
		stdout, stderr, lines, err := run(t, "FAKE_LAG=3")
		if err != nil {
			t.Fatalf("upgrade failed: %v\n%s", err, stderr)
		}
		ordered(t, lines, []string{
			"observedGeneration", "observedGeneration", "observedGeneration", "observedGeneration",
			"updateRevision",
			evict + "quicbaas-2/eviction",
			evict + "quicbaas-1/eviction",
			evict + "quicbaas-0/eviction",
		})
		if !strings.Contains(stdout, "all three replicas run rev-new") {
			t.Errorf("stdout = %q, want it to report all three on rev-new", stdout)
		}
		if strings.Contains(stdout, "already runs") {
			t.Errorf("stdout = %q: a replica was skipped on the stale revision", stdout)
		}
	})

	t.Run("controller never reconciles", func(t *testing.T) {
		_, stderr, lines, err := run(t, "FAKE_LAG=1000")
		if err == nil {
			t.Fatal("upgrade succeeded although the controller never observed the new generation")
		}
		if !strings.Contains(stderr, "has not observed generation 2 (observed 1)") {
			t.Errorf("stderr = %q, want it to name the unobserved generation", stderr)
		}
		absent(t, lines, "updateRevision", "/eviction")
	})

	t.Run("replacement on the wrong revision", func(t *testing.T) {
		stdout, stderr, lines, err := run(t, "FAKE_REPLACED_REV=rev-other")
		if err == nil {
			t.Fatal("upgrade succeeded although a replacement came back on another revision")
		}
		if !strings.Contains(stderr, "quicbaas-2 came back on rev-other, not rev-new") {
			t.Errorf("stderr = %q, want it to name the replacement's revision", stderr)
		}
		ordered(t, lines, []string{evict + "quicbaas-2/eviction"})
		absent(t, lines, "quicbaas-1/eviction")
		if strings.Contains(stdout, "all three replicas run") {
			t.Errorf("stdout = %q, want no success report", stdout)
		}
	})
}
