package testsuite_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.jacobcolvin.com/x/stringtest"

	"go.jacobcolvin.com/x/jsonschema/internal/testsuite"
)

func TestCompatible(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		compatibility string
		err           error
		draft7        bool
		draft2020     bool
	}{
		"absent":                     {compatibility: "", draft7: true, draft2020: true},
		"minimum below both":         {compatibility: "6", draft7: true, draft2020: true},
		"minimum is inclusive":       {compatibility: "7", draft7: true, draft2020: true},
		"minimum between":            {compatibility: "2019", draft2020: true},
		"unreleased":                 {compatibility: "9999"},
		"maximum is inclusive":       {compatibility: "<=7", draft7: true},
		"maximum below both":         {compatibility: "<=6"},
		"single release":             {compatibility: "=2020", draft2020: true},
		"single release between":     {compatibility: "=2019"},
		"closed range":               {compatibility: "6,<=2019", draft7: true},
		"closed range above draft 7": {compatibility: "2019,<=2020", draft2020: true},
		"single release then open":   {compatibility: "=3,7", draft7: true, draft2020: true},
		"open on both ends":          {compatibility: "<=3,2019", draft2020: true},
		"range with a gap":           {compatibility: "4,<=6,9999"},
		"unknown operator":           {compatibility: "<7", err: testsuite.ErrCompatibility},
		"not a number":               {compatibility: "draft7", err: testsuite.ErrCompatibility},
		"empty constraint":           {compatibility: "7,", err: testsuite.ErrCompatibility},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			draft2020, err := testsuite.Compatible(tc.compatibility, testsuite.Draft2020)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tc.draft2020, draft2020)

			draft7, err := testsuite.Compatible(tc.compatibility, testsuite.Draft7)
			require.NoError(t, err)
			assert.Equal(t, tc.draft7, draft7)
		})
	}
}

func TestLoad(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "suite.json")
	require.NoError(t, os.WriteFile(path, []byte(stringtest.JoinLF(
		`{"description": "file", "tests": [`,
		`  {"description": "every release", "schema": true, "tests": []},`,
		`  {"description": "old", "compatibility": "<=7", "schema": {}, "tests": []},`,
		`  {"description": "new", "compatibility": "2019", "tags": ["format-assertion"],`,
		`   "schema": {"$ref": "http://localhost:1234/a.json"},`,
		`   "externalSchemas": {"http://localhost:1234/a.json": {"type": "string"}},`,
		`   "tests": [{"description": "string", "data": "a", "valid": true}]}`,
		`]}`,
	)), 0o600))

	old, err := testsuite.Load(path, testsuite.Draft7)
	require.NoError(t, err)
	require.Len(t, old, 2)
	assert.Equal(t, "every release", old[0].Description)
	assert.Equal(t, "old", old[1].Description)

	current, err := testsuite.Load(path, testsuite.Draft2020)
	require.NoError(t, err)
	require.Len(t, current, 2)
	assert.Equal(t, "new", current[1].Description)
	assert.Equal(t, []string{testsuite.TagFormatAssertion}, current[1].Tags)
	assert.Contains(t, current[1].ExternalSchemas, "http://localhost:1234/a.json")
	assert.Equal(t, []testsuite.Case{{Description: "string", Data: []byte(`"a"`), Valid: true}}, current[1].Tests)

	_, err = testsuite.Load(filepath.Join(t.TempDir(), "absent.json"), testsuite.Draft7)
	require.ErrorIs(t, err, os.ErrNotExist)
}
