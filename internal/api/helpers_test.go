package api_test

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/api"
	"idxr/internal/api/apitest"
	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

func TestMain(m *testing.M) {
	// A failing backend is retried; the tests do not sleep between tries.
	llm.StubRetryWaits()
	os.Exit(m.Run())
}

var bg = context.Background()

// models is a fake local service with a chat and an embedding model.
func models(t *testing.T) *llmtest.Server {
	t.Helper()
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	t.Cleanup(srv.Close)
	return srv
}

// indexed is a desk with a configuration, a service, and an index.
func indexed(t *testing.T, fn func(*config.Config)) (*apitest.Desk, *api.Service) {
	t.Helper()
	d := apitest.New(t)
	d.Configure(fn)
	svc := d.Service()
	d.Index(svc, "")
	return d, svc
}

// wantCode fails the test unless fail has the code.
func wantCode(t *testing.T, what string, fail *api.Error, code string) {
	t.Helper()
	if fail == nil {
		t.Fatalf("%s: no error, want %s", what, code)
	}
	if fail.Code != code {
		t.Fatalf("%s: %v, want %s", what, fail, code)
	}
}

// keys is the sorted key set of a document, as its JSON has it.
func keys(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("%s is not an object: %v", data, err)
	}
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	for i := range names {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	return strings.Join(names, " ")
}

func text(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// unchanged runs fn and fails the test when anything under one of the
// directories was created, removed, or changed.
func unchanged(t *testing.T, what string, fn func(), dirs ...string) {
	t.Helper()
	before := make([]map[string]string, len(dirs))
	for i, dir := range dirs {
		before[i] = apitest.Tree(t, dir)
	}
	fn()
	for i, dir := range dirs {
		if after := apitest.Tree(t, dir); !reflect.DeepEqual(after, before[i]) {
			t.Fatalf("%s changed %s:\nbefore %v\nafter  %v", what, dir, before[i], after)
		}
	}
}

// confirmation is the egress confirmation the index of the notes records.
func confirmation(t *testing.T, d *apitest.Desk) string {
	t.Helper()
	file := d.IndexFile(d.Notes)
	if _, err := os.Stat(file); err != nil {
		return "(no index)"
	}
	s, err := index.OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	v, err := s.Meta(index.MetaConfirmedEgress)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
