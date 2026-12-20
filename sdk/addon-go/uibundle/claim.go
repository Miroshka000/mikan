package uibundle

import "strings"

// pathKind is what a path seen so far stands for, by which take tells a path that comes twice;
// 0 is a path not seen.
type pathKind uint8

const (
	pathFile   pathKind = iota + 1 // a file's
	pathDir                        // a directory's own entry
	pathParent                     // a folder of another path, with no entry of its own so far
)

// The refusals of a path that comes twice, for the author.
const (
	reasonTwice      = "the path comes twice, in one case of its letters or another, a directory's and a file's alike: macOS and Windows unpack App.js and app.js to one file"
	reasonFileFolder = "a file and a folder of one name, in one case of its letters or another: a tar reader makes the one over the other or stops at it"
)

// claim records path, the path of the entry the archive names name, a directory's when dir
// is true, and refuses one that comes twice. Paths count in lower case, as macOS and Windows
// unpack App.js and app.js to one file; the name pattern has ASCII alone. The folders of a
// path count too, as every tar reader makes them: a file of a folder's name is the file for
// one reader and the folder for another. A directory's own entry may follow the paths in it,
// where some writers put it.
func (w *walker) claim(name, path string, dir bool) error {
	key := strings.ToLower(path)
	if err := w.claimFolders(name, key); err != nil {
		return err
	}
	switch kind := w.seen[key]; {
	case kind == pathFile || kind == pathDir:
		return entryRefusal(name, reasonTwice)
	case kind == pathParent && !dir:
		return entryRefusal(name, reasonFileFolder)
	case dir:
		w.seen[key] = pathDir
	default:
		w.seen[key] = pathFile
	}
	return nil
}

// claimFolders records the folders of key, a path in lower case, the deepest first, and
// refuses one that is a file's path. It stops at a folder seen before: its own folders are
// recorded already, and none of them is a file's path, as claim refuses a file of a
// folder's path.
func (w *walker) claimFolders(name, key string) error {
	for end := strings.LastIndex(key, pathSeparator); end >= 0; end = strings.LastIndex(key[:end], pathSeparator) {
		switch w.seen[key[:end]] {
		case pathFile:
			return entryRefusal(name, reasonFileFolder)
		case pathDir, pathParent:
			return nil
		}
		w.seen[key[:end]] = pathParent
	}
	return nil
}
