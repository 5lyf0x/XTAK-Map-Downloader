package main

func validMapStyle(s string) bool {
	switch s {
	case "midnight", "tactical", "cyan", "atlas", "amber", "status", "relief", "blueprint", "heatmap", "markers":
		return true
	}
	return false
}
