//go:build js && wasm

// Command tsqlwasm is the T-SQL code for the browser (ADR-0008): the lexer
// for syntax coloring and the analyzer for IntelliSense. It runs in a Web
// Worker and exposes:
//
//	tsqlHighlight(text) -> Uint32Array of [start, end, class] triples
//	tsqlComplete(text, pos, server, database) -> JSON completion
//	tsqlSignature(text, pos, server, database) -> JSON signature
//	tsqlHover(text, pos, server, database) -> JSON description
//	tsqlUpper(text, end) -> [start, word in capitals], or null
//	tsqlPair(text, pos) -> [start, end, start, end] of a pair, [start, end], or null
//	tsqlNames(server, what, database, json) -> error text or ""
//
// Offsets are UTF-16 code units. Build with `make wasm`.
package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strconv"
	"syscall/js"
	"unicode/utf8"

	"godbmanager/internal/lang/tsql"
)

// catalogs holds what is known about each server, by the key the page uses
// for it (the connection profile).
var catalogs = map[string]*tsql.Catalog{}

func catalog(server string) *tsql.Catalog {
	c := catalogs[server]
	if c == nil {
		c = &tsql.Catalog{}
		catalogs[server] = c
	}
	return c
}

// expose gives a function to the page. A bug in it must not end the program:
// all editors would be without colors and suggestions until a reload.
func expose(name string, fn func(args []js.Value) any) {
	js.Global().Set(name, js.FuncOf(func(_ js.Value, args []js.Value) (out any) {
		defer func() {
			if err := recover(); err != nil {
				js.Global().Get("console").Call("error", name+": "+fmt.Sprint(err))
				out = js.Null()
			}
		}()
		return fn(args)
	}))
}

func main() {
	uint8Array := js.Global().Get("Uint8Array")
	uint32Array := js.Global().Get("Uint32Array")
	expose("tsqlHighlight", func(args []js.Value) any {
		if len(args) != 1 || args[0].Type() != js.TypeString {
			return js.Null()
		}
		spans := tsql.Highlight(args[0].String())
		buf := make([]byte, len(spans)*12)
		for i, s := range spans {
			binary.LittleEndian.PutUint32(buf[i*12:], uint32(s.Start))
			binary.LittleEndian.PutUint32(buf[i*12+4:], uint32(s.End))
			binary.LittleEndian.PutUint32(buf[i*12+8:], uint32(s.Class))
		}
		u8 := uint8Array.New(len(buf))
		js.CopyBytesToJS(u8, buf)
		return uint32Array.New(u8.Get("buffer"))
	})
	expose("tsqlComplete", func(args []js.Value) any {
		text := args[0].String()
		r := tsql.Complete(text, byteOffset(text, args[1].Int()), args[3].String(), catalog(args[2].String()))
		return toJSON(struct {
			From  int               `json:"from"`
			To    int               `json:"to"`
			Items []tsql.Suggestion `json:"items"`
			More  bool              `json:"more"`
			Soft  bool              `json:"soft"`
			Open  bool              `json:"open"`
			Need  tsql.Need         `json:"need"`
		}{unitOffset(text, r.From), unitOffset(text, r.To), r.Items, r.More, r.Soft, r.Open, r.Need})
	})
	expose("tsqlSignature", func(args []js.Value) any {
		text := args[0].String()
		r := tsql.SignatureAt(text, byteOffset(text, args[1].Int()), args[3].String(), catalog(args[2].String()))
		r.From = unitOffset(text, r.From)
		return toJSON(r)
	})
	expose("tsqlHover", func(args []js.Value) any {
		text := args[0].String()
		r := tsql.HoverAt(text, byteOffset(text, args[1].Int()), args[3].String(), catalog(args[2].String()))
		r.From, r.To = unitOffset(text, r.From), unitOffset(text, r.To)
		return toJSON(r)
	})
	expose("tsqlUpper", func(args []js.Value) any {
		text := args[0].String()
		start, up, ok := tsql.UpperWord(text, byteOffset(text, args[1].Int()))
		if !ok {
			return js.Null()
		}
		return []any{unitOffset(text, start), up}
	})
	expose("tsqlPair", func(args []js.Value) any {
		text := args[0].String()
		p, ok := tsql.PairAt(text, byteOffset(text, args[1].Int()))
		if !ok {
			return js.Null()
		}
		out := []any{unitOffset(text, p.At[0]), unitOffset(text, p.At[1])}
		if !p.Alone {
			out = append(out, unitOffset(text, p.Other[0]), unitOffset(text, p.Other[1]))
		}
		return out
	})
	expose("tsqlNames", func(args []js.Value) any {
		c, db, data := catalog(args[0].String()), args[2].String(), []byte(args[3].String())
		var err error
		switch args[1].String() {
		case "databases":
			names := []string{}
			if err = json.Unmarshal(data, &names); err == nil {
				c.Databases = names
			}
		case "objects":
			var o tsql.Objects
			if err = json.Unmarshal(data, &o); err == nil {
				c.SetObjects(db, o)
			}
		case "columns":
			var cols map[string][]tsql.ColumnInfo
			if err = json.Unmarshal(data, &cols); err == nil {
				for k, list := range cols {
					if id, convErr := strconv.ParseInt(k, 10, 64); convErr == nil {
						c.SetColumns(db, id, list)
					}
				}
			}
		case "info":
			var info map[string]tsql.ObjectDetail
			if err = json.Unmarshal(data, &info); err == nil {
				for k, x := range info {
					if id, convErr := strconv.ParseInt(k, 10, 64); convErr == nil {
						c.SetInfo(db, id, x)
					}
				}
			}
		}
		if err != nil {
			return err.Error()
		}
		return ""
	})
	select {}
}

func toJSON(v any) any {
	out, err := json.Marshal(v)
	if err != nil {
		return js.Null()
	}
	return string(out)
}

// byteOffset turns a UTF-16 offset into a byte offset.
func byteOffset(s string, units int) int {
	for i, r := range s {
		if units <= 0 {
			return i
		}
		units--
		if r >= 0x10000 {
			units--
		}
	}
	return len(s)
}

func unitOffset(s string, bytes int) int {
	n := 0
	for i := 0; i < bytes && i < len(s); {
		if s[i] < utf8.RuneSelf {
			i++
			n++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		n++
		if r >= 0x10000 {
			n++
		}
	}
	return n
}
