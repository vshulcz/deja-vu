package sources

import (
	"bufio"
	"bytes"
	"errors"
	"os"
	"strings"
	"time"
	"unicode"
)

// AiderSessionAt is the id ParseAiderFile gives the session an aider started
// at launch is writing, when the file was offset bytes long then: the one
// header past offset stamped from launch's second to a minute after it. ""
// when no header is there yet, or when two are: two aiders started together on
// one history, each a second or two before writing its header, and nothing
// says which is whose. A file shorter than offset was replaced, and its last
// session is the one being written.
//
// The id hangs on every header before it (two launches in one second count
// up), so the whole file is walked, with the parser's own rule for what a
// header is: the mark at the start of a line outside a code fence.
func AiderSessionAt(path string, offset int64, launch time.Time) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	if st, err := f.Stat(); err != nil || st.Size() < offset {
		offset = -1
	}
	starts := map[string]int{}
	var fenceChar byte
	var fenceLen int
	idx := 0
	last, found := "", ""
	from, until := launch.Truncate(time.Second), launch.Add(time.Minute)
	var pos int64
	r := bufio.NewReader(f)
	for {
		at := pos
		line := readAiderLookupLine(r, &pos)
		if pos == at {
			break
		}
		if fenceLen == 0 && line.header {
			idx++
			ts, _ := time.ParseInLocation("2006-01-02 15:04:05", line.timestamp, localZone())
			id := aiderSessionID(path, ts, idx, starts)
			if offset >= 0 && at >= offset && !ts.Before(from) && !ts.After(until) {
				if found != "" {
					return ""
				}
				found = id
			}
			last = id
			continue
		}
		// Before the first header the parser reads nothing, fences included.
		if idx == 0 {
			continue
		}
		if fenceLen == 0 {
			fenceChar, fenceLen = line.char, line.length
		} else if line.bare && line.char == fenceChar && line.length >= fenceLen {
			fenceChar, fenceLen = 0, 0
		}
	}
	if offset < 0 {
		return last
	}
	return found
}

type aiderLookupLine struct {
	timestamp string
	header    bool
	char      byte
	length    int
	bare      bool
}

func readAiderLookupLine(reader *bufio.Reader, pos *int64) aiderLookupLine {
	raw, err := reader.ReadSlice('\n')
	*pos += int64(len(raw))
	first := bytes.TrimPrefix(raw, []byte("\ufeff"))
	var line aiderLookupLine
	if stamp, ok := bytes.CutPrefix(first, []byte(aiderSessionMark)); ok {
		return readAiderLookupHeader(reader, pos, stamp, err)
	}
	line.char, line.length, _ = parseAiderOpeningFence(string(first))
	inRun := line.length > 0 && line.length == len(bytes.TrimLeft(first, " "))
	line.bare = line.length > 0 && isAiderClosingFence(strings.TrimRight(string(first), " \t\r\n"), line.char, line.length)
	for errors.Is(err, bufio.ErrBufferFull) {
		raw, err = reader.ReadSlice('\n')
		*pos += int64(len(raw))
		if line.length == 0 {
			continue
		}
		if inRun {
			for len(raw) > 0 && raw[0] == line.char {
				line.length++
				raw = raw[1:]
			}
			inRun = len(raw) == 0
		}
		if line.char == '`' && bytes.IndexByte(raw, '`') >= 0 {
			line = aiderLookupLine{}
		} else if len(bytes.Trim(raw, " \t\r\n")) != 0 {
			line.bare = false
		}
	}
	return line
}

func readAiderLookupHeader(reader *bufio.Reader, pos *int64, part []byte, err error) aiderLookupLine {
	var stamp []byte
	var header, overflow bool
	for {
		header = header || len(bytes.TrimRight(part, " \t\r\n")) > 0
		if len(stamp) == 0 {
			part = bytes.TrimLeftFunc(part, unicode.IsSpace)
		}
		if len(stamp) < reader.Size() {
			stamp = append(stamp, part...)
		} else if len(bytes.TrimSpace(part)) != 0 {
			overflow = true
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			break
		}
		part, err = reader.ReadSlice('\n')
		*pos += int64(len(part))
	}
	if overflow {
		return aiderLookupLine{header: true}
	}
	return aiderLookupLine{header: header, timestamp: string(bytes.TrimSpace(stamp))}
}
