package unit

import (
	"errors"
	"slices"
	"testing"
)

func defs(after map[string][]string, names ...string) []Definition {
	out := make([]Definition, 0, len(names))
	for _, name := range names {
		out = append(out, Definition{Name: name, After: after[name]})
	}
	return out
}


func TestValidateName(t *testing.T) {
	for _, name := range []string{"proxy", "routing-1", "data_path.v2", "A"} {
		if err := ValidateName(name); err != nil {
			t.Errorf("ValidateName(%q) = %v", name, err)
		}
	}
	long := make([]byte, maxNameLen+1)
	for i := range long {
		long[i] = 'a'
	}
	for _, name := range []string{"", ".", "..", ".x", "a/b", "a b", "a\x00b", string(long)} {
		var invalid *InvalidUnitNameError
		if err := ValidateName(name); !errors.As(err, &invalid) {
			t.Errorf("ValidateName(%q) = %v, want InvalidUnitNameError", name, err)
		}
	}
}

func TestOrder_NoDependenciesKeepsTheGivenOrder(t *testing.T) {
	got, err := Order(defs(nil, "c", "a", "b"))
	if err != nil {
		t.Fatalf("Order: %v", err)
	}
	if want := []string{"c", "a", "b"}; !slices.Equal(got, want) {
		t.Fatalf("Order = %q, want %q", got, want)
	}
}

func TestOrder_StartsEachUnitAfterItsDependencies(t *testing.T) {
	got, err := Order(defs(map[string][]string{
		"web":   {"db", "cache"},
		"cache": {"db"},
	}, "web", "cache", "db", "log"))
	if err != nil {
		t.Fatalf("Order: %v", err)
	}
	if want := []string{"db", "cache", "web", "log"}; !slices.Equal(got, want) {
		t.Fatalf("Order = %q, want %q", got, want)
	}
}

func TestOrder_ACycleIsRefusedAndNamed(t *testing.T) {
	_, err := Order(defs(map[string][]string{
		"a": {"b"},
		"b": {"c"},
		"c": {"a"},
	}, "x", "a", "b", "c"))
	var cycle *DependencyCycleError
	if !errors.As(err, &cycle) {
		t.Fatalf("Order error = %v, want *DependencyCycleError", err)
	}
	if want := []string{"a", "b", "c", "a"}; !slices.Equal(cycle.Units, want) {
		t.Fatalf("cycle = %q, want %q", cycle.Units, want)
	}
}

func TestOrder_ASelfDependencyIsACycle(t *testing.T) {
	_, err := Order(defs(map[string][]string{"a": {"a"}}, "a"))
	var cycle *DependencyCycleError
	if !errors.As(err, &cycle) || !slices.Equal(cycle.Units, []string{"a", "a"}) {
		t.Fatalf("Order error = %v, want a cycle a -> a", err)
	}
}

func TestOrder_AnUnknownDependencyIsRefused(t *testing.T) {
	_, err := Order(defs(map[string][]string{"a": {"missing"}}, "a"))
	var unknown *UnknownUnitError
	if !errors.As(err, &unknown) || unknown.Unit != "missing" {
		t.Fatalf("Order error = %v, want *UnknownUnitError for missing", err)
	}
}
