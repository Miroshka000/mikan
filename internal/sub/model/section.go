package model

// Section is a named block of servers the admin puts in order for the clients (#347): in the
// formats with groups (Clash, sing-box) it is a group of its own, in the others (share links,
// Xray JSON) a prefix of its servers' names.
type Section struct {
	ID int64
	// Name is the section's heading and the name of its group; it passes ValidName.
	Name string
	// Prefix goes before the names of its servers in the formats without groups; "": none.
	Prefix string
}
