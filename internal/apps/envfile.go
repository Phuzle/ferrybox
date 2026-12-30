package apps

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// VariablePattern is what a variable's name must match: what docker compose
// reads in .env and in ${NAME}.
var VariablePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,199}$`)

// CheckVariableName says why name can't be a variable, or nil. Besides
// VariablePattern, docker compose takes its own settings from .env
// (COMPOSE_*, DOCKER_*): those names, and a few that steer programs, are
// kept out.
func CheckVariableName(name string) error {
	if !VariablePattern.MatchString(name) {
		return fmt.Errorf("%q can't be the name of a variable: letters, digits and _ only, not a digit first", name)
	}
	up := strings.ToUpper(name)
	if IsDomainVariable(up) {
		return fmt.Errorf("%s can't be a variable: ferrybox fills it from the app's domain", name)
	}
	if up == "PATH" || up == "LC_ALL" {
		return fmt.Errorf("%s can't be a variable: it steers the programs on the host", name)
	}
	for _, p := range []string{"COMPOSE_", "DOCKER_", "BUILDKIT_", "BUILDX_", "LD_"} {
		if strings.HasPrefix(up, p) {
			return fmt.Errorf("%s can't be a variable: names that start with %s steer docker compose or the programs on the host", name, p)
		}
	}
	return nil
}

// MaxValue is the longest value ferrybox writes into .env.
const MaxValue = 64 << 10

// CheckValue says why a value can't go into .env unchanged, or nil.
//
// docker compose reads a value in single quotes as it is: $ stays a $, line
// breaks and tabs stay, and a backslash stays a backslash, except that \'
// is a quote. So a quote is written as \', and the two things that can't be
// written are a backslash right before a quote and a backslash at the end:
// compose would read the first as a quote and the second as the start of an
// escaped closing quote. Measured with docker compose 2 and 5.
func CheckValue(v string) error {
	switch {
	case len(v) > MaxValue:
		return fmt.Errorf("it is longer than %d KB", MaxValue>>10)
	case strings.ContainsRune(v, 0):
		return fmt.Errorf("it holds a NUL byte")
	case strings.Contains(v, `\'`):
		return fmt.Errorf(`docker compose can't read a backslash right before a quote (\') in a value`)
	case strings.HasSuffix(v, `\`):
		return fmt.Errorf("docker compose can't read a value that ends in a backslash")
	}
	return nil
}

// WriteEnv writes entries as .env for docker compose: one NAME='value' a
// line, sorted by name, each value in single quotes with ' written as \'.
// A name or value that can't be written unchanged is refused, naming it but
// never showing the value.
func WriteEnv(entries []EnvEntry) (string, error) {
	sorted := slices.Clone(entries)
	slices.SortFunc(sorted, func(a, b EnvEntry) int { return strings.Compare(a.Name, b.Name) })
	var b strings.Builder
	for i, e := range sorted {
		if err := CheckVariableName(e.Name); err != nil {
			return "", err
		}
		if i > 0 && sorted[i-1].Name == e.Name {
			return "", fmt.Errorf("the variable %s is there twice", e.Name)
		}
		if err := CheckValue(e.Value); err != nil {
			return "", fmt.Errorf("the value of %s can't be sent: %w", e.Name, err)
		}
		b.WriteString(e.Name)
		b.WriteString("='")
		b.WriteString(strings.ReplaceAll(e.Value, "'", `\'`))
		b.WriteString("'\n")
	}
	return b.String(), nil
}
