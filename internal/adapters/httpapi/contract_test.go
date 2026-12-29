package httpapi

import (
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/shanja-glinka/breans-speech/client"
	"github.com/shanja-glinka/breans-speech/contract"
	"github.com/shanja-glinka/breans-speech/internal/app"
	"github.com/shanja-glinka/breans-speech/internal/domain"
	"github.com/shanja-glinka/breans-speech/internal/ports"
)

func names(t reflect.Type) []string {
	var fields []string
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous {
			fields = append(fields, names(f.Type)...)
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name != "-" {
			fields = append(fields, name)
		}
	}
	return fields
}

func compare(t *testing.T, name string, want, got []string) {
	t.Helper()
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(want, got) {
		t.Errorf("%s differs from OpenAPI: want %v, got %v", name, want, got)
	}
}

func TestOpenAPI(t *testing.T) {
	paths, schemas, ok := strings.Cut(contract.OpenAPI, "  schemas:\n")
	if !ok {
		t.Fatal("missing component schemas")
	}
	var path string
	var expected, actual []string
	for _, line := range strings.Split(paths, "\n") {
		if strings.HasPrefix(line, "  /") {
			path = strings.TrimSuffix(strings.TrimSpace(line), ":")
		}
		switch line {
		case "    get:", "    post:", "    put:", "    delete:":
			expected = append(expected, strings.ToUpper(strings.TrimSuffix(strings.TrimSpace(line), ":"))+" "+path)
		}
	}
	for _, r := range routes {
		actual = append(actual, r.pattern)
	}
	compare(t, "routes", expected, actual)
	multipartFields := regexp.MustCompile(`(?m)^                (\w+): \{`).FindAllStringSubmatch(paths, -1)
	var jobFields []string
	for _, m := range multipartFields {
		jobFields = append(jobFields, m[1])
	}
	compare(t, "job form", jobFields, []string{"audio", "options"})
	shapes := map[string][]any{
		"Options":       {client.Request{}},
		"Job":           {domain.Job{}, client.Job{}},
		"Transcript":    {domain.Transcript{}, client.Transcript{}},
		"Segment":       {domain.Segment{}, client.Segment{}},
		"Plan":          {domain.Selection{}, client.Plan{}},
		"Model":         {app.ModelStatus{}, client.Model{}},
		"Limit":         {domain.Coverage{}, client.Limit{}},
		"Status":        {app.Status{}, client.Status{}},
		"Setting":       {ports.Setting{}, client.Setting{}},
		"Error":         {domain.Error{}, client.Error{}},
		"OpenAIRequest": {},
	}
	// The contract uses block schemas and single-line flow mappings.
	// Inspect both forms so compact types cannot escape the comparison.
	starts := regexp.MustCompile(`(?m)^    (\w+):`).FindAllStringSubmatchIndex(schemas, -1)
	if len(starts) != len(shapes) {
		t.Fatal("schema count changed")
	}
	for i, m := range starts {
		end := len(schemas)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		key := schemas[m[2]:m[3]]
		_, props, ok := strings.Cut(schemas[m[1]:end], "properties:")
		if !ok || shapes[key] == nil {
			t.Fatalf("unrecognised schema %s", key)
		}
		pattern := `(?m)^        (\w+):`
		if strings.HasPrefix(props, " {") {
			pattern = `(\w+): \{`
		}
		var want []string
		for _, match := range regexp.MustCompile(pattern).FindAllStringSubmatch(props, -1) {
			want = append(want, match[1])
		}
		if key == "OpenAIRequest" {
			compare(t, key, want, slices.Clone(openAIFields))
		}
		for _, shape := range shapes[key] {
			compare(t, key, want, names(reflect.TypeOf(shape)))
		}
	}
}
