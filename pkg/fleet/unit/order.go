package unit

// maxNameLen bounds a unit name so its notify socket path stays well inside
// the kernel's sun_path limit.
const maxNameLen = 64

// ValidateName reports whether name can name a unit: 1 to 64 letters,
// digits, '.', '_' or '-', not starting with '.'. Such a name is one path
// component, never "." or "..", so it is used as is for the unit's notify
// socket and cgroup leaf and two distinct names never share either.
func ValidateName(name string) error {
	switch {
	case name == "":
		return &InvalidUnitNameError{Unit: name, Reason: "empty"}
	case len(name) > maxNameLen:
		return &InvalidUnitNameError{Unit: name, Reason: "longer than 64 bytes"}
	case name[0] == '.':
		return &InvalidUnitNameError{Unit: name, Reason: "starts with '.'"}
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '.' && c != '_' && c != '-' {
			return &InvalidUnitNameError{Unit: name, Reason: "only letters, digits, '.', '_' and '-' are allowed"}
		}
	}
	return nil
}

// validateUnits checks every unit name and that no two units share one.
func validateUnits(defs []Definition) error {
	seen := make(map[string]bool, len(defs))
	for _, def := range defs {
		if err := ValidateName(def.Name); err != nil {
			return err
		}
		if seen[def.Name] {
			return &InvalidUnitNameError{Unit: def.Name, Reason: "listed twice"}
		}
		seen[def.Name] = true
	}
	return nil
}

// Order returns the names of defs in an order that starts every unit after
// the units its After names: a stable topological order, in which units
// that do not depend on each other keep their order in defs. A name in After
// that no definition carries is UnknownUnitError, and dependencies that form a
// cycle are DependencyCycleError naming the units in it.
func Order(defs []Definition) ([]string, error) {
	index := make(map[string]int, len(defs))
	for i, def := range defs {
		if _, dup := index[def.Name]; !dup {
			index[def.Name] = i
		}
	}
	for _, def := range defs {
		for _, dep := range def.After {
			if _, ok := index[dep]; !ok {
				return nil, &UnknownUnitError{Unit: dep}
			}
		}
	}
	placed := make(map[string]bool, len(defs))
	order := make([]string, 0, len(defs))
	for len(order) < len(index) {
		progressed := false
		for i, def := range defs {
			if placed[def.Name] || index[def.Name] != i || !allPlaced(def.After, placed) {
				continue
			}
			placed[def.Name] = true
			order = append(order, def.Name)
			progressed = true
			// Restart from the top so an earlier unit that has just become
			// startable goes before a later one.
			break
		}
		if !progressed {
			return nil, &DependencyCycleError{Units: findCycle(defs, index, placed)}
		}
	}
	return order, nil
}

func allPlaced(names []string, placed map[string]bool) bool {
	for _, name := range names {
		if !placed[name] {
			return false
		}
	}
	return true
}

// findCycle walks After edges among the units not yet placed, from the first
// of them in defs, until it reaches a unit it has already visited; the path
// from that unit back to itself is the cycle, its first unit repeated at the
// end. Every unplaced unit has an unplaced dependency, so the walk always
// finds one.
func findCycle(defs []Definition, index map[string]int, placed map[string]bool) []string {
	var start string
	for _, def := range defs {
		if !placed[def.Name] {
			start = def.Name
			break
		}
	}
	seen := map[string]int{}
	var path []string
	for name := start; ; {
		if at, ok := seen[name]; ok {
			return append(path[at:], name)
		}
		seen[name] = len(path)
		path = append(path, name)
		next := ""
		for _, dep := range defs[index[name]].After {
			if !placed[dep] {
				next = dep
				break
			}
		}
		if next == "" {
			return path
		}
		name = next
	}
}
