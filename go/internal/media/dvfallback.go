package media

// HasHDR10Fallback says whether a Dolby Vision video can also be shown as plain HDR10 (a player or screen without
// Dolby Vision then still gets HDR). The answer comes from the Dolby Vision configuration written inside the file, not
// from the name of the release.
func HasHDR10Fallback(v *Video) (bool, string) {
	if v == nil || v.DV == nil {
		return false, "no Dolby Vision in the file"
	}
	p, c := -1, -1
	if v.DV.Profile != nil {
		p = *v.DV.Profile
	}
	if v.DV.Compat != nil {
		c = *v.DV.Compat
	}
	switch {
	case p == 5:
		return false, "profile 5: a single Dolby Vision layer, no HDR10 picture"
	case c == 1:
		return true, "HDR10 compatible (profile 8.1)"
	case p == 7:
		return true, "profile 7 (UHD Blu-ray): its base layer is HDR10"
	case c == 2:
		return false, "its fallback is SDR (profile 8.2), not HDR10"
	case c == 4:
		return false, "its fallback is HLG (profile 8.4), not HDR10"
	case c == 0:
		return false, "the file says it has no fallback picture"
	}
	return false, "the file does not say whether it has an HDR10 fallback"
}
