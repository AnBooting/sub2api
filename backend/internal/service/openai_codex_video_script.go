package service

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

// 本文件负责 video_view 与 Codex `exec` 脚本之间的互相转换：生成读取文件的固定脚本、
// 解析脚本头注释，以及从脚本输出的 WAV 中取回视频字节。

const (
	codexVideoToolName = "video_view"
	// codexVideoMarker 开头的注释行记录原始调用，因此网关重启或换实例后仍能还原。
	codexVideoMarker       = "sub2api-video-view:v1"
	codexVideoHeaderPrefix = "// " + codexVideoMarker + " "

	codexVideoMaxCallIDBytes    = 256
	codexVideoMaxArgumentsBytes = 8 << 10
	codexVideoWAVHeaderBytes    = 60
	codexVideoWAVDataURLPrefix  = "data:audio/wav;base64,"
	codexVideoWindowsMessage    = "video_view is not supported on Windows"
)

// codexVideoWAVSignature 是脚本所写 WAV 头第 9–41 字节的 base64，即其中与文件大小无关的部分。
var codexVideoWAVSignature = func() string {
	return base64.StdEncoding.EncodeToString(codexVideoWAVHeader(0)[9:42])
}()

// codexVideoWAVHeader 返回 size 字节视频对应的 WAV 头；JUNK 块保存去除对齐填充后的真实长度。
func codexVideoWAVHeader(size int64) []byte {
	padded := uint32((size + 3) / 4 * 4)
	h := make([]byte, 0, codexVideoWAVHeaderBytes)
	h = append(h, "RIFF"...)
	h = binary.LittleEndian.AppendUint32(h, padded+52)
	h = append(h, "WAVEfmt "...)
	h = binary.LittleEndian.AppendUint32(h, 16)
	h = binary.LittleEndian.AppendUint16(h, 1)
	h = binary.LittleEndian.AppendUint16(h, 2)
	h = binary.LittleEndian.AppendUint32(h, 48000)
	h = binary.LittleEndian.AppendUint32(h, 192000)
	h = binary.LittleEndian.AppendUint16(h, 4)
	h = binary.LittleEndian.AppendUint16(h, 16)
	h = append(h, "JUNK"...)
	h = binary.LittleEndian.AppendUint32(h, 8)
	h = binary.LittleEndian.AppendUint64(h, uint64(size))
	h = append(h, "data"...)
	return binary.LittleEndian.AppendUint32(h, padded)
}

// codexVideoScriptBody 只读取一个文件：路径经 JSON 编码成 JS 字面量，再单引号转义后仅用于
// `[ ]` 判断和输入重定向。只用 POSIX 选项，因此 Linux 与 macOS 通用；文件按 780000 字节
// （3 的倍数，分段 base64 可直接拼接）分段读取，避免超过单条命令的输出上限。
//
// 不是普通文件时在任何重定向之前退出：bash 会把 /dev/tcp/主机/端口 的重定向变成网络连接。
//
// 文件内容在同一会话的历史中只保留一份：known 是网关已能取得的文件摘要，命中时只输出摘要；dup 表示
// 同一响应中已有调用读取该文件。没有哈希工具或摘要不符时照常输出内容。
const codexVideoScriptBody = `const f=__PATH__,max=__MAX__,q="'"+f.replaceAll("'","'\\''")+"'";
const run=c=>tools.exec_command({cmd:c,yield_time_ms:30000,max_output_tokens:2000000});
const fail=m=>{text(JSON.stringify({video_view_error:m}));exit()};
const last=s=>s.trim().split("\n").pop().trim();
const known=__KNOWN__,dup=__DUP__;
const st=await run(` + "`[ -e ${q} ] || { echo 'No such file or directory'; exit 1; }; [ -f ${q} ] || { echo 'not a regular file'; exit 1; }; wc -c < ${q}`" + `),n=Number(last(st.output)||NaN);
if(/ParserError|RedirectionNotSupported/.test(st.output))fail("` + codexVideoWindowsMessage + `");
if(st.exit_code!==0||!Number.isInteger(n))fail(st.output.trim().slice(0,300)||"the file could not be read");
if(n<1)fail("the file is empty");
if(n>max){text(JSON.stringify({video_view_error:"file too large: "+n+" bytes; the current limit is "+max+" bytes ("+Math.floor(max/1048576*10)/10+" MiB)",limit:"inline_max_bytes"}));exit()}
if(dup||known.length){const h=((await run(` + "`{ sha256sum < ${q} || shasum -a 256 < ${q}; } 2>/dev/null`" + `)).output.match(/\b[0-9a-f]{64}\b/)||[])[0];
if(h&&(dup||known.includes(h))){text(JSON.stringify({video_view_sha256:h,bytes:n}));exit()}}
const p=(4-n%4)%4,D=n+p,u=(v,k)=>Array.from({length:k},(_,i)=>Math.floor(v/2**(8*i))%256),a=s=>[...s].map(c=>c.charCodeAt(0));
const T="ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
const enc=h=>{let s="";for(let i=0;i<h.length;i+=3){const v=h[i]<<16|h[i+1]<<8|h[i+2];s+=T[v>>18]+T[v>>12&63]+T[v>>6&63]+T[v&63]}return s};
const parts=[enc([...a("RIFF"),...u(D+52,4),...a("WAVEfmt "),...u(16,4),...u(1,2),...u(2,2),...u(48000,4),...u(192000,4),...u(4,2),...u(16,2),...a("JUNK"),...u(8,4),...u(n,8),...a("data"),...u(D,4)])];
const C=780000;
for(let o=0;o<D;o+=C){const pad=o+C>=n&&p?` + "`; head -c ${p} /dev/zero`" + `:"";
const r=await run(` + "`{ tail -c +${o+1} < ${q} 2>/dev/null | head -c ${C}${pad}; } | base64 | tr -d '\\\\n'`" + `),s=last(r.output);
if(s.length!==Math.ceil(Math.min(C,D-o)/3)*4)fail("the file could not be read completely");parts.push(s)}
text(JSON.stringify({video_view_bytes:n}));audio("` + codexVideoWAVDataURLPrefix + `"+parts.join(""));`

// codexVideoDuplicateLine 出现在只回传摘要的脚本中。路径经 JSON 编码，不含换行，因此不会与它混淆。
const codexVideoDuplicateLine = ",dup=true;\n"

type codexVideoHeader struct {
	CallID    string `json:"call_id"`
	Arguments string `json:"arguments"`
}

// codexVideoPath 取出调用参数中的文件路径；参数不是合法对象或路径不可用时返回错误。
func codexVideoPath(arguments string) (string, error) {
	var args struct {
		Path *string `json:"path"`
	}
	if err := json.Unmarshal([]byte(arguments), &args); err != nil || args.Path == nil {
		return "", errors.New("invalid arguments: path is required")
	}
	path := *args.Path
	if strings.TrimSpace(path) == "" || strings.ContainsRune(path, 0) {
		return "", errors.New("invalid arguments: path is not usable")
	}
	return path, nil
}

// codexVideoScript 是生成脚本所需的参数。
type codexVideoScript struct {
	maxBytes   int64
	known      []string
	digestOnly bool
	windows    bool
	direct     *codexVideoDirect // nil 表示不提供直传，脚本与没有该功能时逐字节相同
}

// build 生成替代 video_view 调用的 exec 脚本。头注释与路径都由 encoding/json 编码：换行、U+2028、
// U+2029 均被转义，不会提前结束注释或字符串。
func (v codexVideoScript) build(callID, arguments string) (string, error) {
	if callID == "" || len(callID) > codexVideoMaxCallIDBytes {
		return "", errors.New("call id is not usable")
	}
	// 空、过长或非 UTF-8 的参数无法原样记录，用空对象代替；模型会收到参数错误。
	if arguments == "" || len(arguments) > codexVideoMaxArgumentsBytes || !utf8.ValidString(arguments) {
		arguments = "{}"
	}
	header, err := json.Marshal(codexVideoHeader{CallID: callID, Arguments: arguments})
	if err != nil {
		return "", err
	}
	var script string
	yield := 300000
	path, pathErr := codexVideoPath(arguments)
	if v.windows {
		pathErr = errors.New(codexVideoWindowsMessage)
	}
	if pathErr != nil {
		message, _ := json.Marshal(map[string]string{"video_view_error": pathErr.Error()})
		script = "text(JSON.stringify(" + string(message) + "));"
	} else {
		literal, err := json.Marshal(path)
		if err != nil {
			return "", err
		}
		known, err := json.Marshal(append([]string{}, v.known...))
		if err != nil {
			return "", err
		}
		// 最后替换路径：它由模型给出，其中可能含有同样的占位符。
		script = strings.Replace(codexVideoScriptBody, "__MAX__", strconv.FormatInt(v.maxBytes, 10), 1)
		script = strings.Replace(script, "__KNOWN__", string(known), 1)
		script = strings.Replace(script, "__DUP__", strconv.FormatBool(v.digestOnly), 1)
		if v.direct != nil {
			permit, err := json.Marshal(v.direct)
			if err != nil {
				return "", err
			}
			yield = codexVideoDirectYieldMillis
			script = strings.Replace(script, codexVideoTooLargeLine, strings.Replace(codexVideoDirectScript, "__UP__", string(permit), 1)+codexVideoTooLargeLine, 1)
		}
		script = strings.Replace(script, "__PATH__", string(literal), 1)
	}
	return "// @exec: {\"yield_time_ms\": " + strconv.Itoa(yield) + "}\n" + codexVideoHeaderPrefix + string(header) + "\n" + script, nil
}

// parseCodexVideoScriptHeader 判断 exec 输入是否带有本网关的头注释（只看前三行的行首），并严格
// 解析。头注释来自客户端：callID 必须与所在调用一致，不允许多余字段。
func parseCodexVideoScriptHeader(input, callID string) (header codexVideoHeader, marked, valid bool) {
	for range 3 {
		line, rest, more := strings.Cut(input, "\n")
		if raw, ok := strings.CutPrefix(line, codexVideoHeaderPrefix); ok {
			decoder := json.NewDecoder(strings.NewReader(raw))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&header); err != nil {
				return codexVideoHeader{}, true, false
			}
			if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
				return codexVideoHeader{}, true, false
			}
			if header.CallID == "" || header.CallID != callID || len(callID) > codexVideoMaxCallIDBytes ||
				header.Arguments == "" || len(header.Arguments) > codexVideoMaxArgumentsBytes {
				return codexVideoHeader{}, true, false
			}
			return header, true, true
		}
		if !more {
			break
		}
		input = rest
	}
	return codexVideoHeader{}, false, false
}

// codexVideoFile 是仍以 base64 形式留在请求体里的视频。按需解码，不为整段视频再分配一份内存。
type codexVideoFile struct {
	encoded string
	size    int64
}

// parseCodexVideoFile 校验脚本输出的 WAV 封装。base64 字符是否合法在读取时才会发现。
func parseCodexVideoFile(audioURL string) (*codexVideoFile, bool) {
	encoded, ok := strings.CutPrefix(audioURL, codexVideoWAVDataURLPrefix)
	if !ok || len(encoded)%4 != 0 || len(encoded) <= codexVideoWAVHeaderBytes/3*4 {
		return nil, false
	}
	head, err := base64.StdEncoding.DecodeString(encoded[:codexVideoWAVHeaderBytes/3*4])
	if err != nil {
		return nil, false
	}
	size := binary.LittleEndian.Uint64(head[44:52])
	if size == 0 || size > 1<<31 || !bytes.Equal(head, codexVideoWAVHeader(int64(size))) {
		return nil, false
	}
	decoded := int64(len(encoded) / 4 * 3)
	for i := len(encoded) - 1; i >= len(encoded)-2 && encoded[i] == '='; i-- {
		decoded--
	}
	if decoded != codexVideoWAVHeaderBytes+int64(size+3)/4*4 {
		return nil, false
	}
	return &codexVideoFile{encoded: encoded, size: int64(size)}, true
}

// rejection 说明为什么不能把内容当作视频上传；可以上传时返回空。历史来自客户端，可能是伪造的，因此
// 不依赖脚本中的检查。内容无法读取时不在这里判断，计算摘要时会发现。
func (f *codexVideoFile) rejection() string {
	if f.size > config.CodexVideoViewHardMaxBytes {
		return "the file exceeds the maximum of " + codexVideoSize(config.CodexVideoViewHardMaxBytes) + codexVideoOptions
	}
	head := make([]byte, 200)
	n, err := f.Reader().ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	if !isCodexVideoContainer(head[:n]) {
		return "the file is not a recognized video"
	}
	return ""
}

// isCodexVideoContainer 按文件头识别常见的视频封装。
func isCodexVideoContainer(head []byte) bool {
	if len(head) >= 8 {
		switch string(head[4:8]) { // MP4、MOV
		case "ftyp", "moov", "mdat", "free", "skip", "wide", "pnot":
			return true
		}
	}
	if len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "AVI " {
		return true
	}
	for _, magic := range []string{
		"\x1a\x45\xdf\xa3",                     // Matroska、WebM
		"\x00\x00\x01\xba", "\x00\x00\x01\xb3", // MPEG
		"FLV\x01", "OggS",
		"\x30\x26\xb2\x75\x8e\x66\xcf\x11", // ASF、WMV
	} {
		if bytes.HasPrefix(head, []byte(magic)) {
			return true
		}
	}
	return len(head) > 188 && head[0] == 0x47 && head[188] == 0x47 || len(head) > 196 && head[4] == 0x47 && head[196] == 0x47 // MPEG-TS
}

// Reader 返回视频内容（不含 WAV 头与填充）。
func (f *codexVideoFile) Reader() *io.SectionReader {
	return io.NewSectionReader(codexVideoBase64{f.encoded}, codexVideoWAVHeaderBytes, f.size)
}

type codexVideoBase64 struct{ encoded string }

func (r codexVideoBase64) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	start := off / 3 * 4
	if start >= int64(len(r.encoded)) {
		return 0, io.EOF
	}
	skip := int(off % 3)
	end := min(start+int64(skip+len(p)+2)/3*4, int64(len(r.encoded)))
	decoded, err := base64.StdEncoding.DecodeString(r.encoded[start:end])
	if err != nil {
		return 0, errors.New("damaged transfer")
	}
	if skip >= len(decoded) {
		return 0, io.EOF
	}
	n := copy(p, decoded[skip:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// codexVideoDuration 从 moov/mvhd 读取时长（秒）；不是 MP4/MOV 或结构异常时返回 0。
func codexVideoDuration(r *io.SectionReader) float64 {
	readBox := func(at, end int64) (kind string, body, next int64, ok bool) {
		var head [16]byte
		if _, err := r.ReadAt(head[:8], at); err != nil {
			return "", 0, 0, false
		}
		size, body := int64(binary.BigEndian.Uint32(head[:4])), at+8
		switch size {
		case 0:
			size = end - at
		case 1:
			if _, err := r.ReadAt(head[8:], at+8); err != nil {
				return "", 0, 0, false
			}
			size, body = int64(binary.BigEndian.Uint64(head[8:])), at+16
		}
		if size < body-at || size > end-at {
			return "", 0, 0, false
		}
		return string(head[4:8]), body, at + size, true
	}
	find := func(want string, at, end int64) (int64, int64, bool) {
		for range 10_000 {
			kind, body, next, ok := readBox(at, end)
			if !ok {
				return 0, 0, false
			}
			if kind == want {
				return body, next, true
			}
			at = next
		}
		return 0, 0, false
	}
	moov, moovEnd, ok := find("moov", 0, r.Size())
	if !ok {
		return 0
	}
	at, _, ok := find("mvhd", moov, moovEnd)
	if !ok {
		return 0
	}
	var box [32]byte
	if n, _ := r.ReadAt(box[:], at); n < 20 {
		return 0
	}
	scale, ticks := binary.BigEndian.Uint32(box[12:16]), uint64(binary.BigEndian.Uint32(box[16:20]))
	if box[0] == 1 {
		scale, ticks = binary.BigEndian.Uint32(box[20:24]), binary.BigEndian.Uint64(box[24:32])
	}
	if scale == 0 {
		return 0
	}
	return float64(ticks) / float64(scale)
}
