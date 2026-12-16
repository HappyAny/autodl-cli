// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type step struct{ method, path, body, reply string }
type stub func(*http.Request) (*http.Response, error)

func (s stub) RoundTrip(r *http.Request) (*http.Response, error) { return s(r) }

const fakeToken = "fake-autodl-token-0123456789"
const pro = "/api/v1/dev/instance/pro/"

func setup(t *testing.T) {
	t.Helper()
	t.Setenv("AUTODL_HOME", t.TempDir())
	t.Setenv("AUTODL_TOKEN", fakeToken)
}

func invoke(t *testing.T, input string, code int, calls []step, args ...string) string {
	t.Helper()
	var out, errors bytes.Buffer
	transport := stub(func(r *http.Request) (*http.Response, error) {
		if len(calls) == 0 {
			t.Fatalf("unexpected network request: %s %s", r.Method, r.URL)
		}
		c := calls[0]
		calls = calls[1:]
		if r.Method != c.method || r.URL.String() != "https://api.autodl.com"+c.path || r.Header.Get("Authorization") != fakeToken {
			t.Errorf("incorrect method, host, path, or Authorization header: %s %s", r.Method, r.URL)
		}
		var b []byte
		if r.Body != nil {
			b, _ = io.ReadAll(r.Body)
		}
		if c.body != "*" {
			fmtJSON := func(data []byte) string {
				var v any
				if len(data) == 0 {
					return ""
				}
				if json.Unmarshal(data, &v) != nil {
					t.Fatal("invalid JSON body")
				}
				x, _ := json.Marshal(v)
				return string(x)
			}
			if fmtJSON(b) != fmtJSON([]byte(c.body)) {
				t.Errorf("%s payload: %s, want %s", c.path, b, c.body)
			}
		}
		reply := "{\"code\":\"Success\",\"data\":" + c.reply + "}"
		if strings.HasPrefix(c.reply, "!") {
			reply = c.reply[1:]
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply)), Header: http.Header{}, Request: r}, nil
	})
	got := run(context.Background(), args, strings.NewReader(input), &out, &errors, transport)
	if len(calls) > 0 {
		t.Errorf("missed %d API calls", len(calls))
	}
	all := out.String() + errors.String()
	if got != code {
		t.Fatalf("%v exit %d want %d, %s", args, got, code, all)
	}
	if strings.Contains(all, fakeToken) {
		t.Fatal("token in output")
	}
	if code == 0 && strings.Contains(" "+strings.Join(args, " ")+" ", " --json ") && !json.Valid(out.Bytes()) {
		t.Fatalf("non-JSON output: %s", all)
	}
	return all
}
func TestDryRunAndGuards(t *testing.T) {
	setup(t)
	t.Setenv("AUTODL_TOKEN", "")
	for _, a := range [][]string{{"version"}, {"--help"}, {"gpus", "--json"}, {"images", "--public"}, {"account", "list"}, {"start", "pro-abc", "--dry-run"}, {"stop", "pro-abc", "--dry-run"}, {"release", "pro-abc", "--dry-run"}, {"save-image", "pro-abc", "--name", "demo", "--dry-run"}} {
		invoke(t, "", 0, nil, a...)
	}
	out := invoke(t, "", 0, nil, "new", "--gpu", "5090", "--image", "image-sample", "--cuda", "12.1", "--dry-run", "--json")
	if !strings.Contains(out, "5090-p") || !strings.Contains(out, "121") {
		t.Fatal(out)
	}
	for _, v := range []string{"0", "5", "-3"} {
		invoke(t, "", 2, nil, "create", "--gpu", "h800", "--image", "image-lab", "--cuda", "118", "--count", v, "--dry-run")
	}
	invoke(t, "", 2, nil, "create", "--gpu", "h800", "--image", "image-lab", "--cuda", "118", "--disk", "501", "--dry-run")
}
func TestAPI(t *testing.T) {
	setup(t)
	const id = "{\"instance_uuid\":\"pro-lab\"}"
	const listBody = "{\"page_index\":1,\"page_size\":10}"
	invoke(t, "", 0, []step{{"POST", pro + "create", "{\"image_uuid\":\"image-local\",\"gpu_spec_uuid\":\"v-48g\",\"req_gpu_amount\":2,\"expand_system_disk_by_gb\":40,\"cuda_v_from\":118,\"data_center_list\":[\"westDC3\"],\"instance_name\":\"训练\",\"start_command\":\"sleep 1\"}", "\"pro-lab\""}},
		"new", "--gpu", "4090", "--count", "2", "--disk", "40", "--image", "image-local", "--cuda", "11.8", "--region", "westDC3", "--name", "训练", "--start-command", "sleep 1", "--yes", "--json")
	invoke(t, "", 0, []step{{"POST", pro + "power_on", "{\"instance_uuid\":\"pro-lab\",\"payload\":\"gpu\"}", "null"}, {"GET", pro + "status", id, "\"running\""}}, "start", "pro-lab", "--yes", "--wait")
	invoke(t, "", 0, []step{{"POST", pro + "power_off", id, "null"}}, "stop", "pro-lab", "--yes")
	invoke(t, "", 0, []step{{"GET", pro + "status", id, "\"shutdown\""}, {"POST", pro + "release", id, "null"}}, "release", "pro-lab", "--confirm", "pro-lab")
	invoke(t, "", 0, []step{{"POST", pro + "image/save", "{\"instance_uuid\":\"pro-lab\",\"image_name\":\"快照\"}", "{\"image_uuid\":\"image-new\"}"}}, "save-image", "pro-lab", "--name", "快照", "--yes")
	invoke(t, "", 0, []step{{"POST", pro + "image/private/list", listBody, "{\"list\":[{\"image_uuid\":\"image-ok\",\"name\":\"A\"}],\"max_page\":1}"}}, "images", "--json")
	out := invoke(t, "", 0, []step{{"POST", "/api/v1/dev/wallet/balance", "", "{\"assets\":12345,\"voucher_balance\":99,\"accumulate\":0}"}}, "balance")
	if !strings.Contains(out, "12.345") {
		t.Fatal(out)
	}
}
func TestRefuseUnsafeChanges(t *testing.T) {
	setup(t)
	invoke(t, "", 2, nil, "start", "pro-a")
	invoke(t, "", 2, nil, "release", "pro-a", "--yes")
	invoke(t, "", 2, nil, "release", "pro-a", "--confirm", "pro-b")
	invoke(t, "", 1, []step{{"GET", pro + "status", "*", "\"running\""}}, "release", "pro-a", "--confirm", "pro-a")
	invoke(t, "", 1, []step{{"POST", pro + "power_on", "*", "!{\"code\":\"NotEnoughGPU\",\"msg\":\"" + fakeToken + "\"}"}}, "start", "pro-a", "--yes")
}
func TestNamesAndPagination(t *testing.T) {
	setup(t)
	pages := []step{
		{"POST", pro + "list", "{\"page_index\":1,\"page_size\":10}", "{\"list\":[{\"name\":\"one\",\"uuid\":\"pro-1\"}],\"max_page\":2}"},
		{"POST", pro + "list", "{\"page_index\":2,\"page_size\":10}", "{\"list\":[{\"name\":\"two\",\"uuid\":\"pro-2\"}],\"max_page\":2}"},
	}
	out := invoke(t, "", 0, pages, "sessions", "--json")
	if !strings.Contains(out, "pro-1") || !strings.Contains(out, "pro-2") {
		t.Fatal(out)
	}
	invoke(t, "", 0, append(pages, step{"GET", pro + "status", "{\"instance_uuid\":\"pro-2\"}", "\"running\""}), "status", "two")
	pages[1].reply = strings.ReplaceAll(pages[1].reply, "two", "one")
	invoke(t, "", 1, pages, "stop", "one", "--yes")
}
func TestSecrets(t *testing.T) {
	setup(t)
	snap := []step{{"GET", pro + "snapshot", "{\"instance_uuid\":\"pro-a\"}", "{\"proxy_host\":\"connect.test.autodl.com\",\"ssh_port\":12345,\"jupyter_domain\":\"host.test.autodl.com:8443\",\"jupyter_token\":\"sensitive-value\",\"root_password\":\"sensitive-value\",\"ssh_command\":\"boom\",\"usage_info\":{\"unknown\":\"sensitive-value\"}}"}}
	for _, args := range [][]string{{"show", "pro-a", "--json"}, {"detail", "pro-a"}, {"ssh", "pro-a", "--print"}, {"jupyter", "pro-a"}} {
		out := invoke(t, "", 0, snap, args...)
		if strings.Contains(out, "sensitive-value") || strings.Contains(out, "boom") {
			t.Fatal("exposed secrets")
		}
	}
}
func TestLoginAndIsolation(t *testing.T) {
	setup(t)
	t.Setenv("AUTODL_TOKEN", "")
	validate := []step{{"POST", pro + "list", "{\"page_index\":1,\"page_size\":1}", "{\"list\":[]}"}}
	invoke(t, fakeToken+"\n", 0, validate, "login", "--token-stdin")
	invoke(t, "", 0, nil, "account", "alias", "default", "work")
	invoke(t, "", 0, []step{{"GET", pro + "status", "*", "\"running\""}}, "--account", "work", "status", "pro-1")
	out := invoke(t, "", 0, nil, "account", "current")
	if strings.TrimSpace(out) != "default" {
		t.Fatal(out)
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("AUTODL_HOME"), "accounts.dat"))
	if err != nil || bytes.Contains(data, []byte(fakeToken)) {
		t.Fatal("DPAPI storage", err)
	}
	invoke(t, "", 0, nil, "logout", "work", "--yes")
	invoke(t, "", 1, nil, "status", "pro-1")
}
