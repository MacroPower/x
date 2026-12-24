// Package testsuite reads the vendored copy of the official JSON Schema Test
// Suite, whose files hold cases for every released dialect side by side.
//
// Each case names the dialects it applies to in its compatibility property, and
// [Load] keeps the cases that apply to one [Release]. A case also carries its
// own external schemas, because two cases may serve different documents under
// one URI.
//
// The package is test-only infrastructure.
package testsuite

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Release is a JSON Schema release as the suite numbers it: the draft number,
// or the year of a dated release.
type Release int

const (
	// Draft7 is Draft-07.
	Draft7 Release = 7
	// Draft2020 is Draft 2020-12.
	Draft2020 Release = 2020
)

const (
	// TagFormatAssertion marks a group that expects format to assert.
	TagFormatAssertion = "format-assertion"
	// TagFormatAnnotation marks a group that expects format to annotate only.
	TagFormatAnnotation = "format-annotation"
)

// ErrCompatibility reports a compatibility property outside the suite's
// grammar.
var ErrCompatibility = errors.New("malformed compatibility")

// Group is one schema with the instances the suite judges against it. The suite
// calls it a test case.
type Group struct {
	// ExternalSchemas maps a retrieval URI to the document it serves. The
	// mapping holds for this group alone.
	ExternalSchemas map[string]jsontext.Value `json:"externalSchemas"`
	// Description names the group.
	Description string `json:"description"`
	// Compatibility names the releases the group applies to. The empty string
	// means every release.
	Compatibility string `json:"compatibility"`
	// Schema is the schema under test.
	Schema jsontext.Value `json:"schema"`
	// Tags names the optional behaviors the group expects.
	Tags []string `json:"tags"`
	// Tests holds the instances.
	Tests []Case `json:"tests"`
}

// Case is one instance and the verdict the suite expects for it.
type Case struct {
	// Description names the case.
	Description string `json:"description"`
	// Data is the instance.
	Data jsontext.Value `json:"data"`
	// Valid is the expected verdict.
	Valid bool `json:"valid"`
}

// Load reads one suite file and returns the groups that apply to release, in
// file order.
func Load(path string, release Release) ([]Group, error) {
	data, err := os.ReadFile(path) //nolint:gosec // Callers pass paths under the vendored testdata.
	if err != nil {
		return nil, fmt.Errorf("read suite file: %w", err)
	}

	var file struct {
		Tests []Group `json:"tests"`
	}

	err = json.Unmarshal(data, &file)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	var groups []Group

	for _, group := range file.Tests {
		ok, err := Compatible(group.Compatibility, release)
		if err != nil {
			return nil, fmt.Errorf("%s: group %q: %w", path, group.Description, err)
		}

		if ok {
			groups = append(groups, group)
		}
	}

	return groups, nil
}

// Compatible reports whether a compatibility property covers release. The
// property is a comma-separated list of constraints in ascending release order:
// "7" means 7 and later, "<=7" means 7 and earlier, and "=7" means 7 alone. The
// last constraint read decides, and the first constraint whose release is not
// below the release under test is the last one read.
func Compatible(compatibility string, release Release) (bool, error) {
	if compatibility == "" {
		return true, nil
	}

	var compatible bool

	for constraint := range strings.SplitSeq(compatibility, ",") {
		digits := strings.TrimLeft(constraint, "<=")

		number, err := strconv.Atoi(digits)
		if err != nil {
			return false, fmt.Errorf("%w: %q", ErrCompatibility, compatibility)
		}

		bound := Release(number)

		switch strings.TrimSuffix(constraint, digits) {
		case "":
			compatible = release >= bound
		case "<=":
			compatible = release <= bound
		case "=":
			compatible = release == bound
		default:
			return false, fmt.Errorf("%w: %q", ErrCompatibility, compatibility)
		}

		if release <= bound {
			break
		}
	}

	return compatible, nil
}
