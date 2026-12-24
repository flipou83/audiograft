//go:build cgo

package engine

// builtHere says whether the file described in the database is one that Audiograft put together (its size tells).
func (c *Ctx) builtHere(it Item) bool {
	last := false
	for _, ch := range c.DB.ChangesOf(it.Key) { // oldest first
		if ch.Outcome == "applied" {
			last = ch.SizeAfter != nil && it.Size > 0 && *ch.SizeAfter == it.Size
		}
	}
	return last
}

// Undone counts the built files that Radarr/Sonarr replaced since a moment.
func (d *DB) Undone(since float64) int {
	if r := d.q("SELECT COUNT(*) FROM history WHERE event='undone' AND ts>=?", since); len(r) > 0 {
		return int(r[0].Int(0))
	}
	return 0
}
