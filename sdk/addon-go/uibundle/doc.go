// Package uibundle reads the bundle of an addon's admin pages (spec §8.6): the archive, a tar
// (ustar or PAX) or a tar in gzip, that PUT /api/v1/addon/ui/bundle uploads and whose sha256
// the manifest names in contributes.ui.bundle. The panel reads an upload with it, and the
// CLI will check a bundle with it before the manifest is signed.
//
// Read takes the body as a stream and keeps the files in memory: nothing reaches a file
// system before every rule holds, and a name of the archive never does at all, as the panel
// stores the files by the sha256 of their contents. The sha256 is over the body as it came,
// gzip and the zeros after the archive's end included. The rules are the contract's
// (spec/addons/points.yaml, ui.pages, bundle), generated into zz_generated.go, and those by
// which every tar reader unpacks the archive to the files the panel took:
//
//   - header blocks of ustar or PAX alone, by their magic: no GNU tar's own format, GNU long
//     name or link name, star's format or a tar older than ustar, nor its old type '\0' of a
//     file; no NUL before the digits of a header's size or checksum, octal digits, spaces
//     and NULs alone in its checksum field, and a number in base-256 that begins with 0x80
//     or 0xff, as GNU tar writes it; at most one PAX header before an entry, its records as
//     POSIX writes them (each key once, each length in decimal digits alone) and zeros after
//     them to the end of their block, none of them empty, each key of at most 500 bytes and
//     with no space or tab at its start, its size record in decimal digits alone and its
//     path record, if any, the entry's name;
//   - only regular files and directories, neither with a link name: no link, device, FIFO,
//     sparse file or PAX record of a sparse file (GNU.sparse.*, SCHILY.realsize,
//     SUN.holesdata), no global PAX header, no directory whose header claims data;
//   - each path, a directory's without one trailing "/", of the name pattern, by which no
//     segment ends with a dot (Windows drops it), without "." or ".." segments and at most
//     PathMax bytes, a name a PAX record gives too; a path comes once in any case of its
//     letters, as macOS and Windows unpack App.js and app.js to one file, a directory and a
//     file of one name included, and no file's path is a folder of another path;
//   - a file's extension, in lower case after the last dot of its name, from the closed table
//     of types;
//   - at most FilesMax files and EntriesMax entries, UnpackedMax bytes of contents (by the
//     size a header claims before a byte of it is read, and by what is read), StreamMax bytes
//     of the tar stream after gunzip and BodyMax bytes of the body;
//   - Entry in the bundle's root, the archive's end-of-archive blocks and only zeros after
//     them, gzip members with no reserved flag bit and nothing after the last one.
package uibundle
