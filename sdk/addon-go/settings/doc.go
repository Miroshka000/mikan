// Package settings is what an addon reads of the form its admin fills in, and what it says of the
// values he is about to save.
//
// A field the admin left empty has no value, and default of the manifest is only what the form
// shows him: keep the addon's own defaults in its code, behind Values.Has.
package settings
