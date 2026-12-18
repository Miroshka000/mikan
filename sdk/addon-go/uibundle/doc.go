// Package uibundle reads the bundle of an addon's admin pages (spec §8.6): the archive, a tar
// (ustar or PAX) or a tar in gzip, that PUT /api/v1/addon/ui/bundle uploads and whose sha256
// the manifest names in contributes.ui.bundle. The panel reads an upload with it, and the
// CLI will check a bundle with it before the manifest is signed.
//
// Read takes the body as a stream and keeps the files in memory: nothing reaches a file
// system before every rule holds, and a name of the archive never does at all, as the panel
// stores the files by the sha256 of their contents. The sha256 is over the body as it came,
// gzip and whatever follows the archive's end included. The rules are the contract's
// (spec/addons/points.yaml, ui.pages, bundle), generated into zz_generated.go:
//
//   - only regular files and directories: no link, device, FIFO, sparse file or PAX
//     GNU.sparse record, no global PAX header;
//   - each path, a directory's without one trailing "/", of the name pattern, without "." or
//     ".." segments and at most PathMax bytes, a name a PAX record or a GNU long name gives
//     too; a path comes once, a directory and a file of one name included;
//   - a file's extension, in lower case after the last dot of its name, from the closed table
//     of types;
//   - at most FilesMax files and EntriesMax entries, UnpackedMax bytes of contents (by the
//     size a header claims before a byte of it is read, and by what is read), StreamMax bytes
//     of the tar stream after gunzip and BodyMax bytes of the body;
//   - Entry in the bundle's root, and the archive's end-of-archive blocks.
package uibundle
