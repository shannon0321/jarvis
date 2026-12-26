// Package builtinmcp defines Persona's built-in MCP packages.
package builtinmcp

import (
	"strings"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
)

const (
	Android     = nodeproto.AndroidSource
	AndroidName = "Android phone"
)

// AndroidReadOnly returns the Android tools that only observe the device.
func AndroidReadOnly() []string {
	return []string{
		"mobile_list_available_devices",
		"mobile_get_screen_size",
		"mobile_take_screenshot",
		"mobile_list_elements_on_screen",
		"mobile_list_apps",
	}
}

// AndroidDenied excludes destructive operations, cloud devices and opaque batches.
func AndroidDenied(raw string) bool {
	switch strings.TrimPrefix(raw, "mobile_") {
	case "uninstall_app", "clear_app_data", "login_to_cloud_provider", "list_remote_devices",
		"allocate_remote_device", "release_remote_device", "batch_commands":
		return true
	}
	return false
}
