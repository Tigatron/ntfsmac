package xpc

import (
	"errors"
	"os"
	"testing"
)

func TestTypedQueries(t *testing.T) {
	client := fixture(t, `input=$(/bin/cat)
case "$input" in
  *'"action":"media-token"'*'"device":"disk9s1"'*) data='{"token":"00000001-0002-0003-0004-000000000005"}' ;;
  *'"action":"media-check"'*'"expected_token":"00000001-0002-0003-0004-000000000005"'*'"write":true'*) data='{"token":"00000001-0002-0003-0004-000000000005","valid":true}' ;;
  *'"action":"session-check"'*) data='{"active":false}' ;;
  *'"action":"helper-version"'*) data='{"version":"fixture"}' ;;
  *'"action":"fda-check"'*) data='{"granted":false}' ;;
  *'"action":"security-status"'*'"device":"disk9s1"'*) data='{"security":{"private_link":"enforced","vpn_route":"notRequired","pf_policy":"unknown","overall":"unknown","reasons":{"overall":"MISSING"}}}' ;;
  *) exit 1 ;;
esac
printf '{"ok":true,"data":%s}\n' "$data"`)
	ctx := t.Context()
	token, err := client.MediaToken(ctx, "disk9s1")
	if err != nil || token == "" {
		t.Fatal(err)
	}
	if valid, err := client.MediaCheck(ctx, "disk9s1", token, true); !valid || err != nil {
		t.Fatal(valid, err)
	}
	if active, err := client.SessionCheck(ctx); active || err != nil {
		t.Fatal(active, err)
	}
	if version, err := client.HelperVersion(ctx); version != "fixture" || err != nil {
		t.Fatal(version, err)
	}
	if granted, err := client.CheckFDA(ctx); granted || err != nil {
		t.Fatal(granted, err)
	}
	if s, err := client.SecurityStatus(ctx, "disk9s1"); err != nil || s.PrivateLink != "enforced" || s.VPNRoute != "notRequired" || s.PFPolicy != "unknown" || s.Reasons["overall"] != "MISSING" {
		t.Fatal(s, err)
	}
}

func TestTypedDeviceRequired(t *testing.T) {
	var c Client
	for _, id := range []string{"", "/Volumes/name", "/dev/disk9", "disk9\n"} {
		_, a := c.MediaToken(t.Context(), id)
		_, b := c.MediaCheck(t.Context(), id, "test", false)
		_, d := c.SecurityStatus(t.Context(), id)
		_, e := c.Mount(t.Context(), MountRequest{Device: id})
		for _, err := range []error{a, b, d, e} {
			if !errors.Is(err, os.ErrInvalid) {
				t.Fatal("device validation reached bridge resolution", err)
			}
		}
	}
}

func TestTypedQueriesRejectMissingData(t *testing.T) {
	c := fixture(t, `/bin/cat >/dev/null
printf '%s' '{"ok":true,"data":{}}'`)
	ctx := t.Context()
	_, a := c.MediaToken(ctx, "disk9")
	_, b := c.MediaCheck(ctx, "disk9", "x", false)
	_, d := c.SessionCheck(ctx)
	_, e := c.HelperVersion(ctx)
	_, f := c.CheckFDA(ctx)
	_, g := c.SecurityStatus(ctx, "disk9")
	for _, err := range []error{a, b, d, e, f, g} {
		if !errors.Is(err, errPayload) {
			t.Fatal(err)
		}
	}
}

func TestCommandRepliesRequireAnExplicitExitCode(t *testing.T) {
	ctx := t.Context()
	opts := MutationOptions{}
	for _, data := range []string{`{}`, `{"exit_code":null}`, `{"exit_code":1}`} {
		c := fixture(t, `/bin/cat >/dev/null
printf '%s' '{"ok":true,"data":`+data+`}'`)
		check := func(_ MutationResult, err error) {
			t.Helper()
			if !errors.Is(err, errPayload) {
				t.Errorf("accepted %s: %v", data, err)
			}
		}
		check(c.Mount(ctx, MountRequest{Device: "disk91"}))
		check(c.Unmount(ctx, "disk91", opts))
		check(c.UnmountAll(ctx, []string{"disk91"}, opts))
		check(c.Teardown(ctx, "disk91", opts))
		check(c.StageRuntime(ctx, "/fixture", opts))
		check(c.RemoveDependencies(ctx, opts))
		check(c.UninstallHelper(ctx, opts))
		check(c.ExitHelper(ctx, opts))
	}
}

func TestNonCommandAcknowledgements(t *testing.T) {
	ctx := t.Context()
	c := fixture(t, `/bin/cat >/dev/null
printf '%s' '{"ok":true,"data":{}}'`)
	opts := MutationOptions{}
	_, install := c.InstallCLIShim(ctx, false, opts)
	_, uninstall := c.UninstallCLIShim(ctx, false, opts)
	_, bless := c.BlessHelper(ctx, "", opts)
	if install != nil || uninstall != nil || bless != nil {
		t.Fatal(install, uninstall, bless)
	}
}

func TestTypedMutations(t *testing.T) {
	ctx := t.Context()
	c := fixture(t, `input=$(/bin/cat)
case "$input" in *'"source":"gui"'*'"op_id":"test"'*'"caller_pid":99'*'"no_auth_prompt":true'*) ;; *) exit 1 ;; esac
case "$input" in
 *'"action":"mount"'*'"device":"disk9s1"'*'"expected_token":"fixture"'*'"driver":"ext"'*) ;;
 *'"action":"unmount"'*'"target":"disk9s1"'*) ;;
 *'"action":"unmount-all"'*'"targets":["disk9s1","disk8"]'*) ;;
 *'"action":"teardown"'*'"session_id":"disk9s1"'*) ;;
 *'"action":"install-cli-shim"'*'"force_backup":true'*) ;;
 *'"action":"uninstall-cli-shim"'*'"restore_backup":true'*) ;;
 *'"action":"stage-runtime"'*'"install_script_path":"/fixture"'*) ;;
 *'"action":"bless-helper"'*'"install_script_path":"/fixture"'*'"also_stage_runtime":true'*) ;;
 *'"action":"remove-dependencies"'*|*'"action":"uninstall-helper"'*|*'"action":"exit-helper"'*) ;;
 *) exit 2 ;;
esac
printf '%s' '{"ok":true,"data":{"exit_code":0}}'`)
	opts := MutationOptions{Source: "gui", OpID: "test", CallerPID: 99, NoAuthPrompt: true}
	check := func(result MutationResult, err error) {
		t.Helper()
		if err != nil || result.ExitCode == nil || *result.ExitCode != 0 {
			t.Fatal(result, err)
		}
	}
	check(c.Mount(ctx, MountRequest{MutationOptions: opts, Device: "disk9s1", Driver: "ext", ExpectedToken: "fixture"}))
	check(c.Unmount(ctx, "disk9s1", opts))
	check(c.UnmountAll(ctx, []string{"disk9s1", "disk8"}, opts))
	check(c.Teardown(ctx, "disk9s1", opts))
	check(c.InstallCLIShim(ctx, true, opts))
	check(c.UninstallCLIShim(ctx, true, opts))
	check(c.StageRuntime(ctx, "/fixture", opts))
	check(c.BlessHelper(ctx, "/fixture", opts))
	check(c.RemoveDependencies(ctx, opts))
	check(c.UninstallHelper(ctx, opts))
	check(c.ExitHelper(ctx, opts))
}
