// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func remotePairingJob() map[string]any {
	return map[string]any{
		"Label":            remotePairingLabel,
		"ProgramArguments": []any{"/usr/libexec/remotepairingdeviced"},
		"MachServices":     map[string]any{"com.apple.dt.remotepairing": true},
		"RunAtLoad":        true,
		"KeepAlive":        true,
		"LaunchEvents":     map[string]any{"example": true},
	}
}

func remotePairingLiveJob() map[string]any {
	return map[string]any{
		"Label":            remotePairingLabel,
		"ProgramArguments": []any{"/usr/libexec/remotepairingdeviced"},
		"MachServices":     map[string]any{"com.apple.dt.remotepairing": true},
		"RunAtLoad":        true,
	}
}

func TestRemotePairingJobs(t *testing.T) {
	const prefix = "/System/Library/LaunchDaemons/"
	const kit = "com.apple.carkitd"
	jobKey := prefix + remotePairingLabel + ".plist"
	for _, tc := range []struct {
		name, product, machine string
		phone                  bool
	}{
		{"default phone", "iPhone OS", "", true},
		{"explicit phone", "iPhone OS", "iPhone14,7", true},
		{"iPad", "iPhone OS", "iPad14,1", false},
		{"watch", "Watch OS", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			put := func(rel string, data map[string]any) string {
				t.Helper()
				path := filepath.Join(root, rel)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := writePlist(path, data); err != nil {
					t.Fatal(err)
				}
				return path
			}
			put("System/Library/CoreServices/SystemVersion.plist", map[string]any{"ProductName": tc.product})
			if tc.machine != "" {
				dir := filepath.Join(root, "System/Library/Caches/idroid")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, identityFile), []byte("machine="+tc.machine+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if phoneRoot(root) != tc.phone {
				t.Fatal("wrong phone service policy")
			}
			jobs := map[string]any{
				prefix + "com.apple.lsd.plist": map[string]any{"Label": "com.apple.lsd"},
				jobKey:                         remotePairingJob(),
				prefix + kit + ".plist":        map[string]any{"Label": kit, "MachServices": map[string]any{kit: true}, "RunAtLoad": true},
			}
			cache := put("System/Library/xpc/launchd.plist", map[string]any{"LaunchDaemons": jobs})
			disabled := put("private/var/db/com.apple.xpc.launchd/disabled.plist",
				map[string]any{remotePairingLabel: true, kit: true, "org.example.preserved": true})
			orig, err := os.ReadFile(cache)
			if err != nil {
				t.Fatal(err)
			}
			boot := func(remotePairing bool) {
				t.Helper()
				args := []string{"-root", root}
				if remotePairing {
					args = append(args, "-remotepairing")
				}
				if err := jobCmd(args); err != nil {
					t.Fatalf("%v: %v", args, err)
				}
				if data, err := os.ReadFile(cache + ".orig"); err != nil || !bytes.Equal(data, orig) {
					t.Fatalf("changed firmware source: %v", err)
				}
				live := readDict(t, cache)["LaunchDaemons"].(map[string]any)
				overrides := readDict(t, disabled)
				if overrides["org.example.preserved"] != true {
					t.Fatal("unrelated override changed")
				}
				enabled := remotePairing && tc.phone
				job, present := live[jobKey]
				_, overridden := overrides[remotePairingLabel]
				if present != enabled || overridden == enabled {
					t.Fatalf("%v: %s present=%t disabled=%v", args, remotePairingLabel, present, overrides[remotePairingLabel])
				}
				if enabled && !reflect.DeepEqual(job, remotePairingLiveJob()) {
					t.Fatalf("%s job = %#v", remotePairingLabel, job)
				}
				if enabled && overrides[remotePairingLabel] != nil {
					t.Fatalf("disabled.plist keeps %s: %v", remotePairingLabel, overrides[remotePairingLabel])
				}
				// The flag brings back RemotePairing alone, never CarPlay's jobs.
				if _, present := live[prefix+kit+".plist"]; present || overrides[kit] != true {
					t.Fatalf("%v changed %s", args, kit)
				}
			}
			boot(false)
			if tc.phone {
				boot(true)
				before, err := os.Stat(cache)
				if err != nil {
					t.Fatal(err)
				}
				boot(true)
				if after, err := os.Stat(cache); err != nil || !os.SameFile(before, after) {
					t.Fatal("a second identical boot rewrote the job cache")
				}
			} else {
				boot(true)
			}
			boot(false)
		})
	}
}

func TestRemotePairingKeepsDnssdOnMDNSResponder(t *testing.T) {
	root := t.TempDir()
	libexec := filepath.Join(root, "usr/libexec")
	xpc := filepath.Join(root, "System/Library/xpc")
	for _, dir := range []string{libexec, xpc} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(libexec, "idroid-daemon"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(xpc, "launchd.plist")
	if err := writePlist(cache, map[string]any{"LaunchDaemons": map[string]any{
		mdnsJobKey: map[string]any{
			"Label":        "com.apple.mDNSResponder",
			"MachServices": map[string]any{"com.apple.dnssd.service": true},
		},
		installerJobKey: installerJob(),
		dnsJobKey:       map[string]any{"Label": "dev.idroid.dns"},
	}}); err != nil {
		t.Fatal(err)
	}
	const service = "com.apple.dnssd.service"
	check := func(keep bool) {
		t.Helper()
		live := readDict(t, cache)["LaunchDaemons"].(map[string]any)
		mdnsServices := live[mdnsJobKey].(map[string]any)["MachServices"].(map[string]any)
		daemonServices, _ := live[daemonJobKey].(map[string]any)["MachServices"].(map[string]any)
		if keep {
			if mdnsServices[service] != true || daemonServices[service] != nil {
				t.Fatalf("keep: mDNSResponder has %v, dev.idroid.daemon has %v", mdnsServices[service], daemonServices[service])
			}
		} else if mdnsServices[service] != nil || daemonServices[service] != true {
			t.Fatalf("take: mDNSResponder has %v, dev.idroid.daemon has %v", mdnsServices[service], daemonServices[service])
		}
	}
	if err := ensureOwnJobs(root, true); err != nil {
		t.Fatal(err)
	}
	check(true)
	before, err := os.Stat(cache)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureOwnJobs(root, true); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(cache); err != nil || !os.SameFile(before, after) {
		t.Fatal("a second keep call rewrote the job cache")
	}
	if err := ensureOwnJobs(root); err != nil {
		t.Fatal(err)
	}
	check(false)
	if err := ensureOwnJobs(root, true); err != nil {
		t.Fatal(err)
	}
	check(true)
}

func TestDataRemotePairing(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	disks := filepath.Join(base, "disks")
	if err := os.MkdirAll(disks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(disks, "disk0s1"), testDiskHeader(), 0o644); err != nil {
		t.Fatal(err)
	}
	sysDir := filepath.Join(root, "System/Library/CoreServices")
	if err := os.MkdirAll(sysDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writePlist(filepath.Join(sysDir, "SystemVersion.plist"), map[string]any{
		"ProductName":        "iPhone OS",
		"ProductBuildVersion": "24B156",
		"ProductVersion":     "27.2.1",
	}); err != nil {
		t.Fatal(err)
	}
	const prefix = "/System/Library/LaunchDaemons/"
	jobKey := prefix + remotePairingLabel + ".plist"
	xpc := filepath.Join(root, "System/Library/xpc")
	if err := os.MkdirAll(xpc, 0o755); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(xpc, "launchd.plist")
	if err := writePlist(cache, map[string]any{"LaunchDaemons": map[string]any{
		prefix + "com.apple.lsd.plist": map[string]any{"Label": "com.apple.lsd"},
		jobKey:                         remotePairingJob(),
	}}); err != nil {
		t.Fatal(err)
	}
	disabled := filepath.Join(root, "private/var/db/com.apple.xpc.launchd/disabled.plist")

	run := func(remotePairing bool) {
		t.Helper()
		args := []string{"-root", root, "-ikernel", "/nonexistent"}
		if remotePairing {
			args = append(args, "-remotepairing")
		}
		if err := dataCmd(args); err != nil {
			t.Fatalf("dataCmd(%v): %v", args, err)
		}
		live := readDict(t, cache)["LaunchDaemons"].(map[string]any)
		overrides := readDict(t, disabled)
		job, present := live[jobKey]
		_, overridden := overrides[remotePairingLabel]
		if present != remotePairing || overridden == remotePairing {
			t.Fatalf("dataCmd(%v): %s present=%t disabled=%v", args, remotePairingLabel, present, overrides[remotePairingLabel])
		}
		if remotePairing && !reflect.DeepEqual(job, remotePairingLiveJob()) {
			t.Fatalf("%s job = %#v", remotePairingLabel, job)
		}
	}
	run(true)
	run(false)
	run(true)
}
