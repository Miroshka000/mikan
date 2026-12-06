package geo

import (
	"bytes"
	"encoding/binary"
	"net/netip"
	"slices"

	"google.golang.org/protobuf/encoding/protowire"
)

// The test bases: a geosite.dat and a MaxMind DB written here, as small as the checks need.

type testList struct {
	name    string
	domains []siteDomain
}

// geositeFile is a GeoSiteList of lists.
func geositeFile(lists ...testList) []byte {
	var out []byte
	for _, l := range lists {
		var site []byte
		site = protowire.AppendTag(site, 1, protowire.BytesType)
		site = protowire.AppendString(site, l.name)
		for _, d := range l.domains {
			var dm []byte
			dm = protowire.AppendTag(dm, 1, protowire.VarintType)
			dm = protowire.AppendVarint(dm, d.kind)
			dm = protowire.AppendTag(dm, 2, protowire.BytesType)
			dm = protowire.AppendString(dm, d.value)
			for _, a := range d.attrs {
				var am []byte
				am = protowire.AppendTag(am, 1, protowire.BytesType)
				am = protowire.AppendString(am, a)
				am = protowire.AppendTag(am, 2, protowire.VarintType)
				am = protowire.AppendVarint(am, 1)
				dm = protowire.AppendTag(dm, 3, protowire.BytesType)
				dm = protowire.AppendBytes(dm, am)
			}
			site = protowire.AppendTag(site, 2, protowire.BytesType)
			site = protowire.AppendBytes(site, dm)
		}
		out = protowire.AppendTag(out, 1, protowire.BytesType)
		out = protowire.AppendBytes(out, site)
	}
	return out
}

// mmdb writes a MaxMind DB of IPv4 networks (record size 24) whose records are values of
// strings, lists of strings and maps of them.
type mmdb struct{ data bytes.Buffer }

// The types of the MaxMind DB's data section.
const (
	mmString = 2
	mmUint16 = 5
	mmUint32 = 6
	mmMap    = 7
	mmUint64 = 9
	mmArray  = 11
)

func (w *mmdb) ctrl(typ, size int) {
	if typ > 7 {
		w.data.WriteByte(byte(size))
		w.data.WriteByte(byte(typ - 7))
		return
	}
	w.data.WriteByte(byte(typ<<5 | size))
}

func (w *mmdb) value(v any) {
	switch v := v.(type) {
	case string:
		w.ctrl(mmString, len(v))
		w.data.WriteString(v)
	case []string:
		w.ctrl(mmArray, len(v))
		for _, s := range v {
			w.value(s)
		}
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		w.ctrl(mmMap, len(keys))
		for _, k := range keys {
			w.value(k)
			w.value(v[k])
		}
	case uint16:
		w.ctrl(mmUint16, 2)
		_ = binary.Write(&w.data, binary.BigEndian, v)
	case uint32:
		w.ctrl(mmUint32, 4)
		_ = binary.Write(&w.data, binary.BigEndian, v)
	case uint64:
		w.ctrl(mmUint64, 8)
		_ = binary.Write(&w.data, binary.BigEndian, v)
	}
}

type mmNode struct {
	child [2]*mmNode
	data  [2]int // the record's offset in the data section; -1: none
}

// mmdbFile is a MaxMind DB of dbType with a record for each network.
func mmdbFile(dbType string, nets map[string]any) []byte {
	var w mmdb
	root := &mmNode{data: [2]int{-1, -1}}
	keys := make([]string, 0, len(nets))
	for k := range nets {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		off := w.data.Len()
		w.value(nets[k])
		insert(root, netip.MustParsePrefix(k), off)
	}
	nodes := []*mmNode{root}
	for i := 0; i < len(nodes); i++ {
		for _, c := range nodes[i].child {
			if c != nil {
				nodes = append(nodes, c)
			}
		}
	}
	var out bytes.Buffer
	for _, n := range nodes {
		for side := range 2 {
			out.Write(record(n, side, nodes))
		}
	}
	out.Write(make([]byte, 16))
	out.Write(w.data.Bytes())
	out.WriteString("\xAB\xCD\xEFMaxMind.com")
	var meta mmdb
	meta.value(map[string]any{
		"binary_format_major_version": uint16(2), "binary_format_minor_version": uint16(0), "build_epoch": uint64(1_800_000_000),
		"database_type": dbType, "description": map[string]any{"en": "test"}, "ip_version": uint16(4),
		"languages": []string{"en"}, "node_count": uint32(len(nodes)), "record_size": uint16(24),
	})
	out.Write(meta.data.Bytes())
	return out.Bytes()
}

func insert(root *mmNode, p netip.Prefix, off int) {
	n, a := root, p.Addr().As4()
	for i := range p.Bits() {
		bit := a[i/8] >> (7 - i%8) & 1
		if i == p.Bits()-1 {
			n.data[bit] = off
			return
		}
		if n.child[bit] == nil {
			n.child[bit] = &mmNode{data: [2]int{-1, -1}}
		}
		n = n.child[bit]
	}
}

// record is a node's record of side, 24 bits: another node, a record of the data section or
// none.
func record(n *mmNode, side int, nodes []*mmNode) []byte {
	count := len(nodes)
	v := count
	switch {
	case n.child[side] != nil:
		v = slices.Index(nodes, n.child[side])
	case n.data[side] >= 0:
		v = count + 16 + n.data[side]
	}
	return []byte{byte(v >> 16), byte(v >> 8), byte(v)}
}
