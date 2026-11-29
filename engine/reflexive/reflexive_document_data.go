/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package reflexive

// The content of a local Document, given the way matter.read gives the data of a
// Matter (engine/reflexive/capacity/read.document.json): inline, at most
// documentInlineMaxBytes per call, a range of bytes or of lines, byte_range saying
// what was given and total_bytes how much there is.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"unicode/utf8"

	"brique_engine/engine/circulation"
)

// documentInlineMaxBytes is the most content one read.document item carries: the
// default inline limit of a Matter, so a larger Document is read range after range.
const documentInlineMaxBytes int64 = 256 << 10

type documentRange struct {
	unit   string
	offset int64
	length int64
	tail   int64
	isTail bool
}

// parseDocumentRange reads the optional data_range of one item.
func parseDocumentRange(raw any, present bool) (documentRange, error) {
	if !present {
		return documentRange{unit: circulation.ValueFramingBytes, offset: 0, length: -1}, nil
	}
	object, ok := raw.(map[string]any)
	if !ok || object == nil {
		return documentRange{}, fmt.Errorf("data_range must be an object")
	}
	unit, _ := object[circulation.KeyUnit].(string)
	if unit == "" {
		unit = circulation.ValueFramingBytes
	}
	if unit != circulation.ValueFramingBytes && unit != circulation.ValueFramingLines {
		return documentRange{}, fmt.Errorf("data_range.unit must be bytes or lines")
	}
	tailRaw, hasTail := object[circulation.KeyTail]
	offsetRaw, hasOffset := object[circulation.KeyOffset]
	lengthRaw, hasLength := object[circulation.KeyLength]
	if hasTail {
		if hasOffset || hasLength {
			return documentRange{}, fmt.Errorf("data_range.tail cannot be combined with offset or length")
		}
		tail, valid := nonNegativeInt64(tailRaw)
		if !valid {
			return documentRange{}, fmt.Errorf("data_range.tail must be a non-negative integer")
		}
		return documentRange{unit: unit, tail: tail, isTail: true}, nil
	}
	if !hasOffset || !hasLength {
		return documentRange{}, fmt.Errorf("data_range requires offset and length, or tail")
	}
	offset, valid := nonNegativeInt64(offsetRaw)
	if !valid {
		return documentRange{}, fmt.Errorf("data_range.offset must be a non-negative integer")
	}
	length, valid := nonNegativeInt64(lengthRaw)
	if !valid {
		return documentRange{}, fmt.Errorf("data_range.length must be a non-negative integer")
	}
	return documentRange{unit: unit, offset: offset, length: length}, nil
}

// nonNegativeInt64 accepts every form a number takes on its way here, as matter.read does: a JSON number decoded as
// float64, an int, or a json.Number (what a request coming from another instance carries).
func nonNegativeInt64(raw any) (int64, bool) {
	switch value := raw.(type) {
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) || value < 0 || value > float64(1<<53-1) {
			return 0, false
		}
		return int64(value), true
	case int:
		return int64(value), value >= 0
	case int64:
		return value, value >= 0
	case json.Number:
		parsed, err := value.Int64()
		return parsed, err == nil && parsed >= 0
	default:
		return 0, false
	}
}

// documentData reads the requested range of the file at abs. A range past the end
// is clipped; a range longer than the inline limit is cut at the limit.
func documentData(abs string, want documentRange) (map[string]any, error) {
	if want.unit == circulation.ValueFramingLines {
		return documentLines(abs, want)
	}
	file, err := os.Open(abs)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	total := info.Size()
	offset, length := want.offset, want.length
	if want.isTail {
		length = min(want.tail, total)
		offset = total - length
	}
	if offset > total {
		return nil, fmt.Errorf("data_range.offset is outside the document")
	}
	if length < 0 || length > total-offset {
		length = total - offset
	}
	length = min(length, documentInlineMaxBytes)
	content := make([]byte, length)
	if _, err := file.ReadAt(content, offset); err != nil && err != io.EOF {
		return nil, err
	}
	data := inlineDocumentData(content, total)
	data["byte_range"] = map[string]any{circulation.KeyOffset: offset, circulation.KeyLength: length}
	return data, nil
}

// documentLines gives whole lines (each with its line feed), as many as the inline
// limit holds; a first line longer than the limit is given cut at the limit.
func documentLines(abs string, want documentRange) (map[string]any, error) {
	content, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	starts := []int64{0} // the byte offset of each line
	for index, value := range content {
		if value == '\n' && index+1 < len(content) {
			starts = append(starts, int64(index+1))
		}
	}
	totalLines := int64(len(starts))
	if len(content) == 0 {
		totalLines = 0
	}
	offset, length := want.offset, want.length
	if want.isTail {
		length = min(want.tail, totalLines)
		offset = totalLines - length
	}
	if offset > totalLines {
		return nil, fmt.Errorf("data_range.offset is outside the document")
	}
	if length < 0 || length > totalLines-offset {
		length = totalLines - offset
	}
	end := func(line int64) int64 { // the byte just after a line
		if line+1 < totalLines {
			return starts[line+1]
		}
		return int64(len(content))
	}
	from, to := int64(len(content)), int64(len(content))
	if length > 0 {
		from = starts[offset]
		for length > 1 && end(offset+length-1)-from > documentInlineMaxBytes {
			length--
		}
		to = min(end(offset+length-1), from+documentInlineMaxBytes)
	}
	data := inlineDocumentData(content[from:to], int64(len(content)))
	data["byte_range"] = map[string]any{circulation.KeyOffset: from, circulation.KeyLength: to - from}
	data["line_range"] = map[string]any{circulation.KeyOffset: offset, circulation.KeyLength: length}
	data[circulation.KeyTotalLines] = totalLines
	return data, nil
}

// inlineDocumentData is the inline form of matter.read data: text as it is, any
// other content in base64.
func inlineDocumentData(content []byte, total int64) map[string]any {
	data := map[string]any{
		circulation.KeyKind:       circulation.ValueDataKindInline,
		circulation.KeySize:       int64(len(content)),
		circulation.KeyTotalBytes: total,
	}
	if utf8.Valid(content) && !bytes.ContainsRune(content, 0) {
		data[circulation.KeyBytes] = string(content)
		return data
	}
	data[circulation.KeyBytes] = content // encoding/json writes a []byte as base64
	data[circulation.KeyEncoding] = circulation.ValueEncodingBase64
	return data
}
