package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Maruf-Hasan1789/peerdrop/internal/transport/pb"
	"google.golang.org/protobuf/proto"
)

// checkComponent verifies that a cleaned name is safe on every platform.
func checkComponent(t *testing.T, name string) {
	t.Helper()
	switch {
	case name == "" || name == "." || name == "..":
		t.Errorf("unsafe name %q", name)
	case len(name) > maxNameBytes:
		t.Errorf("name of %d bytes", len(name))
	case !utf8.ValidString(name):
		t.Errorf("invalid UTF-8 in %q", name)
	case strings.ContainsAny(name, "/\\<>:\"|?*\x00"):
		t.Errorf("forbidden character in %q", name)
	case strings.TrimRight(name, ". ") != name:
		t.Errorf("%q ends in a dot or space", name)
	}
	stem, _, _ := strings.Cut(name, ".")
	if windowsReserved[strings.ToUpper(strings.TrimRight(stem, " "))] {
		t.Errorf("reserved name %q", name)
	}
}

// FuzzSanitizeNames checks that any name or path from a peer is either
// refused or ends up safely inside the download folder.
func FuzzSanitizeNames(f *testing.F) {
	for _, s := range []string{"a.txt", "../x", "a/../../b", "/etc/passwd", `C:\x`, `\\s\share`, "CON", "con .txt",
		"a:b", "x. ", "...", "\x00", "\xff\xfe", "sub/ok.txt", strings.Repeat("é", 200) + ".txt", strings.Repeat("a", 260) + ". "} {
		f.Add(s)
	}
	base := f.TempDir()
	f.Fuzz(func(t *testing.T, s string) {
		if name, err := SanitizeRootName(s); err == nil {
			checkComponent(t, name)
			if p, err := SafeJoin(base, name); err != nil || filepath.Dir(p) != base {
				t.Errorf("root %q joins to %q, %v", s, p, err)
			}
		} else if !errors.Is(err, ErrUnsafeName) {
			t.Errorf("unexpected error %v", err)
		}
		if rel, err := SanitizeRelPath(s); err == nil {
			for _, part := range strings.Split(rel, string(filepath.Separator)) {
				checkComponent(t, part)
			}
			if p, err := SafeJoin(base, rel); err != nil || !strings.HasPrefix(p, base+string(filepath.Separator)) {
				t.Errorf("path %q joins to %q, %v", s, p, err)
			}
		}
	})
}

// FuzzMessages plays an offer and a message twice from a hostile peer to a session whose
// user accepts everything. It must not panic or write outside the downloads.
func FuzzMessages(f *testing.F) {
	encode := func(m *pb.Message) []byte {
		b, err := proto.Marshal(m)
		if err != nil {
			f.Fatal(err)
		}
		return b
	}
	offerOf := func(name, path string, dir bool) []byte {
		h := validOffer()
		h.Roots[0].Name, h.Roots[0].Files[0].Path = name, path
		if dir {
			h.Roots[0].Type = pb.RootEntryType_ROOT_ENTRY_TYPE_DIRECTORY
			h.Roots[0].EmptyFolders = []string{path + ".d", "x/y"}
		}
		return encode(&pb.Message{Type: pb.MessageType_MESSAGE_TYPE_HANDSHAKE, Id: "t1", Payload: &pb.Message_Handshake{Handshake: h}})
	}
	data := make([]byte, testChunk)
	chunk := chunkMsg(0)
	chunk.Type = pb.MessageType_MESSAGE_TYPE_CHUNK
	done := doneMsg(nil)
	done.Type = pb.MessageType_MESSAGE_TYPE_DONE
	f.Add(offerOf("notes.txt", "notes.txt", false), encode(chunk), data)
	f.Add(offerOf("Docs", "a/b.txt", true), encode(chunk), data)
	f.Add(offerOf("../x", "x", false), encode(chunk), data)
	f.Add(offerOf("notes.txt", "notes.txt", false), encode(done), []byte{})
	f.Add([]byte{}, encode(&pb.Message{Type: pb.MessageType_MESSAGE_TYPE_CHUNK}), []byte{1})
	f.Add([]byte{}, encode(&pb.Message{Type: pb.MessageType_MESSAGE_TYPE_DONE}), []byte{})
	f.Add([]byte{}, encode(&pb.Message{Type: pb.MessageType_MESSAGE_TYPE_RESULT}), []byte{})
	f.Add([]byte{}, encode(&pb.Message{Type: pb.MessageType_MESSAGE_TYPE_CONTROL}), []byte{})
	f.Fuzz(func(t *testing.T, first, second, payload []byte) {
		if len(payload) > 1<<16 {
			t.Skip()
		}
		parent := t.TempDir()
		p, _ := newReceiveSession(t, filepath.Join(parent, "Downloads"))
		p.events = acceptAll{}
		p.handleMessage(first, nil)
		p.handleMessage(second, payload)
		p.handleMessage(second, payload)
		p.receiver.connectionLost()
		// Whatever was not finished must be gone.
		downloads, _ := os.ReadDir(filepath.Join(parent, "Downloads"))
		for _, e := range downloads {
			if strings.HasSuffix(e.Name(), stageSuffix) && !strings.Contains(string(first), stageSuffix) {
				t.Errorf("left %q behind", e.Name())
			}
		}
		entries, _ := os.ReadDir(parent)
		for _, e := range entries {
			if e.Name() != "Downloads" {
				t.Errorf("wrote %q outside the downloads", e.Name())
			}
		}
	})
}

type acceptAll struct{ NopEvents }

func (acceptAll) FilesOffered(s *PeerSession, transferId string, roots []*pb.RootEntry, _ int64) {
	var ids []string
	for _, r := range roots {
		ids = append(ids, r.GetId())
	}
	_ = s.Answer(transferId, roots, ids)
}
