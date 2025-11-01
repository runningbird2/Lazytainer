package main

import "strings"

func cloneMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func parseLabelBool(labels map[string]string, prefix, groupName, key string, def bool) bool {
	value, ok := labels[prefix+groupName+"."+key]
	if !ok {
		return def
	}
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case "true", "1", "yes", "on":
		return true
	case "false", "0", "no", "off":
		return false
	default:
		return def
	}
}

func parseInactiveTimeout(labels map[string]string, prefix, groupName, key string, def uint16) (uint16, bool) {
	value, ok := labels[prefix+groupName+"."+key]
	if !ok {
		return def, false
	}
	value = strings.TrimSpace(value)
	if value == "-1" {
		return 0, true
	}
	return def, false
}
