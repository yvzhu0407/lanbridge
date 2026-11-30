package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureZTLocalConfigPreservesSettingsAndAddsTCPFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "local.conf")
	if err := os.WriteFile(path, []byte(`{"settings":{"primaryPort":1234,"otherSetting":"keep"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	oldPort, oldRelay, oldForce, oldSet := os.Getenv("ZT_PORT"), ztTCPFallbackRelay, ztForceTCPRelay, ztForceTCPRelaySet
	t.Cleanup(func() {
		if oldPort == "" {
			_ = os.Unsetenv("ZT_PORT")
		} else {
			_ = os.Setenv("ZT_PORT", oldPort)
		}
		ztTCPFallbackRelay, ztForceTCPRelay, ztForceTCPRelaySet = oldRelay, oldForce, oldSet
	})
	_ = os.Setenv("ZT_PORT", "9995")
	ztTCPFallbackRelay = "relay.example/443"
	ztForceTCPRelay = false
	ztForceTCPRelaySet = true

	if err := ensureZTLocalConfig(dir); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	settings := config["settings"].(map[string]any)
	if settings["primaryPort"] != float64(9995) {
		t.Fatalf("primaryPort=%v", settings["primaryPort"])
	}
	if settings["otherSetting"] != "keep" {
		t.Fatalf("existing setting lost: %v", settings["otherSetting"])
	}
	if settings["allowTcpFallbackRelay"] != true || settings["tcpFallbackRelay"] != "relay.example/443" {
		t.Fatalf("fallback config missing: %v", settings)
	}
	if settings["forceTcpRelay"] != false {
		t.Fatalf("forceTcpRelay=%v", settings["forceTcpRelay"])
	}
}

func TestValidateTCPFallbackRelay(t *testing.T) {
	for _, value := range []string{"relay.example:443", "relay.example", "relay.example/0", "relay.example/65536"} {
		if err := validateTCPFallbackRelay(value); err == nil {
			t.Fatalf("relay %q should be rejected", value)
		}
	}
	for _, value := range []string{"203.0.113.10/443", "[2001:db8::1]/443", "relay.example/8443"} {
		if err := validateTCPFallbackRelay(value); err != nil {
			t.Fatalf("relay %q should be accepted: %v", value, err)
		}
	}
}

func TestEnsureZTLocalConfigRemovesStaleManagedOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "local.conf")
	if err := os.WriteFile(path, []byte(`{"settings":{"tcpFallbackRelay":"old.example/443","forceTcpRelay":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	oldPort, oldRelay, oldForce, oldSet := os.Getenv("ZT_PORT"), ztTCPFallbackRelay, ztForceTCPRelay, ztForceTCPRelaySet
	t.Cleanup(func() {
		if oldPort == "" {
			_ = os.Unsetenv("ZT_PORT")
		} else {
			_ = os.Setenv("ZT_PORT", oldPort)
		}
		ztTCPFallbackRelay, ztForceTCPRelay, ztForceTCPRelaySet = oldRelay, oldForce, oldSet
	})
	_ = os.Setenv("ZT_PORT", "9995")
	ztTCPFallbackRelay = ""
	ztForceTCPRelaySet = false
	if err := ensureZTLocalConfig(dir); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	settings := config["settings"].(map[string]any)
	if _, ok := settings["tcpFallbackRelay"]; ok {
		t.Fatal("stale tcpFallbackRelay was not removed")
	}
	if _, ok := settings["forceTcpRelay"]; ok {
		t.Fatal("stale forceTcpRelay was not removed")
	}
}

func TestEnsureZTLocalConfigRejectsInvalidPort(t *testing.T) {
	dir := t.TempDir()
	oldPort := os.Getenv("ZT_PORT")
	t.Cleanup(func() {
		if oldPort == "" {
			_ = os.Unsetenv("ZT_PORT")
		} else {
			_ = os.Setenv("ZT_PORT", oldPort)
		}
	})
	_ = os.Setenv("ZT_PORT", "not-a-port")
	if err := ensureZTLocalConfig(dir); err == nil {
		t.Fatal("invalid port must fail before writing config")
	}
}
