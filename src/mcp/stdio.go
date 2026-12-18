package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
)

// runStdio 运行 newline-delimited JSON-RPC 的 stdio 传输：
//   - stdout 只写协议消息（每条一行、及时刷新），日志只写 stderr；
//   - 单行上限 1 MiB；超限行丢弃并写 -32700；
//   - 第一个非 ping 请求必须是 initialize；重复 initialize → -32600；
//   - 通知不产生输出；stdin EOF 后退出 0；stdout 写失败退出 1。
func runStdio(ctx context.Context, cfg *Config, proc *Processor, stdin io.Reader, stdout io.Writer, logger *Logger) int {
	br := bufio.NewReaderSize(stdin, 64*1024)
	out := bufio.NewWriterSize(stdout, 64*1024)
	initialized := false

	type readResult struct {
		line    []byte
		tooLong bool
		eof     bool
		err     error
	}
	lines := make(chan readResult, 1)
	go func() {
		for {
			line, tooLong, eof, err := readJSONLine(br, maxMessageBytes)
			select {
			case lines <- readResult{line: line, tooLong: tooLong, eof: eof, err: err}:
			case <-ctx.Done():
				return
			}
			if eof || err != nil {
				return
			}
		}
	}()

	writeResponse := func(resp []byte) bool {
		if len(resp) == 0 {
			return true
		}
		if _, err := out.Write(resp); err != nil {
			return false
		}
		if err := out.WriteByte('\n'); err != nil {
			return false
		}
		if err := out.Flush(); err != nil {
			return false
		}
		return true
	}
	writeProtocolError := func(id []byte, rerr *rpcError) bool {
		return writeResponse(marshalError(json.RawMessage(id), rerr))
	}

	for {
		select {
		case <-ctx.Done():
			return 0
		case rr := <-lines:
			if rr.err != nil {
				logger.error("stdio_read_error")
				return 1
			}
			if rr.eof && len(rr.line) == 0 && !rr.tooLong {
				return 0
			}
			if rr.tooLong {
				if !writeProtocolError(nil, errParse()) {
					return 1
				}
				if rr.eof {
					return 0
				}
				continue
			}
			line := rr.line
			if len(bytes.TrimSpace(line)) == 0 {
				if rr.eof {
					return 0
				}
				continue
			}
			env, errID, rerr := parseEnvelope(line)
			if rerr != nil {
				if !writeResponse(marshalError(errID, rerr)) {
					return 1
				}
				if rr.eof {
					return 0
				}
				continue
			}
			if !env.HasID {
				// 通知：接受并忽略（含 notifications/initialized、notifications/cancelled 与未知通知）。
				if rr.eof {
					return 0
				}
				continue
			}
			call := &callContext{Transport: "stdio", PAT: cfg.PAT}
			if env.Method == "tools/call" {
				call.RequestID = proc.newRequestID()
			}
			var res handleResult
			switch env.Method {
			case "initialize":
				if initialized {
					res = handleResult{Response: marshalError(env.ID, errInvalidRequest("Already initialized"))}
				} else {
					res = proc.HandleEnvelope(ctx, env, call)
					if res.InitializeOK {
						initialized = true
					}
				}
			case "ping":
				res = proc.HandleEnvelope(ctx, env, call)
			default:
				if !initialized {
					res = handleResult{Response: marshalError(env.ID, errInvalidRequest("Not initialized"))}
				} else {
					res = proc.HandleEnvelope(ctx, env, call)
				}
			}
			if !writeResponse(res.Response) {
				return 1
			}
			if rr.eof {
				return 0
			}
		}
	}
}

// readJSONLine 读取一行（不含换行符），限制换行前行字节数不超过 limit。
// 超限时丢弃整行并返回 tooLong=true；EOF 时返回已读到的最后一行（可能无换行）。
func readJSONLine(br *bufio.Reader, limit int) (line []byte, tooLong bool, eof bool, err error) {
	var acc []byte
	for {
		frag, rerr := br.ReadSlice('\n')
		if rerr == nil {
			content := frag[:len(frag)-1]
			if len(acc)+len(content) > limit {
				return nil, true, false, nil
			}
			acc = append(acc, content...)
			return acc, false, false, nil
		}
		if rerr == bufio.ErrBufferFull {
			if len(acc)+len(frag) > limit {
				// 丢弃本行剩余字节直到换行或 EOF。
				for {
					_, derr := br.ReadSlice('\n')
					if derr == bufio.ErrBufferFull {
						continue
					}
					if derr == nil {
						return nil, true, false, nil
					}
					if derr == io.EOF {
						return nil, true, true, nil
					}
					return nil, true, false, derr
				}
			}
			acc = append(acc, frag...)
			continue
		}
		if rerr == io.EOF {
			if len(acc)+len(frag) > limit {
				return nil, true, true, nil
			}
			if len(frag) == 0 {
				return nil, false, true, nil
			}
			acc = append(acc, frag...)
			return acc, false, true, nil
		}
		return nil, false, false, rerr
	}
}
