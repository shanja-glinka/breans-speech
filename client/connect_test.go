package client

import (
	"errors"
	"strings"
	"testing"

	"github.com/shanja-glinka/breans-speech/internal/domain"
)

func TestVersions(t *testing.T) {
	releases := []string{"0.1.0-dev", "0.1.0", "0.2.0-alpha", "0.2.0-alpha.1", "0.2.0-alpha.beta", "0.2.0-beta", "0.2.0-beta.2", "0.2.0-beta.11", "0.2.0-rc.1", "0.2.0-rc.10000000000000000000000000", "0.2.0", "0.10.0"}
	for i, a := range releases {
		for j, b := range releases {
			n, ok := versions("v"+a+"+build.09", b)
			if !ok || n < 0 != (i < j) || n > 0 != (i > j) {
				t.Errorf("%s versus %s: %d %v", a, b, n, ok)
			}
		}
	}
	for _, v := range []string{"1.0.0", "0.1", "0.01.0", "0.2.0-", "0.2.0-rc.01", "0.2.0-a..b", "0.2.0+", "0.2.0+x_y"} {
		if _, ok := versions(v, "0.2.0"); ok {
			t.Errorf("accepted %q", v)
		}
	}
}

func TestStartupDiagnostic(t *testing.T) {
	const safe = `{"code":"home_unsafe","message":"untrusted"}`
	for _, tc := range []struct {
		input string
		want  domain.Code
	}{
		{strings.Repeat("x", domain.StartupLineBytes*3) + "\n" + safe + "\n", domain.HomeUnsafe},
		{safe + "\nother\n", domain.ServiceUnavailable},
		{strings.Repeat(" ", domain.StartupLineBytes) + safe, domain.ServiceUnavailable},
		{`{"code":"unknown"}`, domain.ServiceUnavailable},
		{`{"code":"setting_invalid"}`, domain.SettingInvalid},
	} {
		for _, size := range []int{1, 77, len(tc.input)} {
			var d diagnostic
			for rest := tc.input; rest != ""; {
				n := min(size, len(rest))
				if _, err := d.Write([]byte(rest[:n])); err != nil || len(d) > domain.StartupLineBytes+1 {
					t.Fatal("unbounded diagnostic")
				}
				rest = rest[n:]
			}
			var e *Error
			if !errors.As(d.failure(), &e) || *e != *fail(tc.want) {
				t.Fatalf("chunk %d: %v", size, e)
			}
		}
	}
}
