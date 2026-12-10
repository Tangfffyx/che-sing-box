package main

// 流量统计：通过 sing-box 的流量统计接口（v2ray_api，gRPC）按账号读取上下行，读完即清零。
// 只用 Go 自带的 HTTP/2，不需要 grpcurl 等额外组件。

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Traffic 是一个账号在两次读取之间的增量
type Traffic struct{ Up, Down int64 }

const statsPrefix = "user>>>"

// queryTraffic 读取全部账号的流量并清零；sing-box 没在运行时返回错误
func queryTraffic(port int) (map[string]Traffic, error) {
	// 请求：QueryStatsRequest{patterns: ["user>>>"], reset: true}
	var req []byte
	req = protoBytes(req, 3, []byte(statsPrefix))
	req = append(req, 0x10, 0x01)
	body := make([]byte, 5+len(req))
	binary.BigEndian.PutUint32(body[1:5], uint32(len(req)))
	copy(body[5:], req)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	url := fmt.Sprintf("http://127.0.0.1:%d/v2ray.core.app.stats.command.StatsService/QueryStats", port)
	hr, _ := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	hr.Header.Set("Content-Type", "application/grpc")
	hr.Header.Set("TE", "trailers")
	resp, err := grpcClient.Do(hr)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	status := resp.Trailer.Get("Grpc-Status")
	if status == "" {
		status = resp.Header.Get("Grpc-Status")
	}
	if status != "" && status != "0" {
		return nil, fmt.Errorf("流量统计接口返回错误 %s：%s", status, resp.Trailer.Get("Grpc-Message"))
	}
	res := map[string]Traffic{}
	for len(data) >= 5 {
		n := int(binary.BigEndian.Uint32(data[1:5]))
		if len(data) < 5+n {
			return nil, errors.New("流量统计数据不完整")
		}
		msg := data[5 : 5+n]
		data = data[5+n:]
		// QueryStatsResponse{repeated Stat stat = 1}；Stat{name = 1, value = 2}
		err := protoEach(msg, func(field int, v uint64, b []byte) {
			if field != 1 || b == nil {
				return
			}
			var name string
			var value int64
			protoEach(b, func(f int, v uint64, bb []byte) {
				switch f {
				case 1:
					name = string(bb)
				case 2:
					value = int64(v)
				}
			})
			// user>>>账号名>>>traffic>>>uplink / downlink
			parts := strings.Split(name, ">>>")
			if len(parts) != 4 || parts[0] != "user" || parts[2] != "traffic" || value == 0 {
				return
			}
			t := res[parts[1]]
			switch parts[3] {
			case "uplink":
				t.Up += value
			case "downlink":
				t.Down += value
			}
			res[parts[1]] = t
		})
		if err != nil {
			return nil, err
		}
	}
	return res, nil
}

var grpcClient = func() *http.Client {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	return &http.Client{Transport: &http.Transport{Protocols: p}, Timeout: 5 * time.Second}
}()

func protoVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func protoBytes(b []byte, field int, v []byte) []byte {
	b = protoVarint(b, uint64(field)<<3|2)
	b = protoVarint(b, uint64(len(v)))
	return append(b, v...)
}

// protoEach 逐个读取 protobuf 字段：varint 字段给 v，长度字段给 b
func protoEach(msg []byte, fn func(field int, v uint64, b []byte)) error {
	readVarint := func() (uint64, error) {
		var v uint64
		for shift := 0; shift < 64; shift += 7 {
			if len(msg) == 0 {
				return 0, errors.New("流量统计数据格式不对")
			}
			c := msg[0]
			msg = msg[1:]
			v |= uint64(c&0x7f) << shift
			if c < 0x80 {
				return v, nil
			}
		}
		return 0, errors.New("流量统计数据格式不对")
	}
	for len(msg) > 0 {
		key, err := readVarint()
		if err != nil {
			return err
		}
		field, wire := int(key>>3), key&7
		switch wire {
		case 0:
			v, err := readVarint()
			if err != nil {
				return err
			}
			fn(field, v, nil)
		case 2:
			n, err := readVarint()
			if err != nil || uint64(len(msg)) < n {
				return errors.New("流量统计数据格式不对")
			}
			fn(field, 0, msg[:n])
			msg = msg[n:]
		case 1:
			if len(msg) < 8 {
				return errors.New("流量统计数据格式不对")
			}
			msg = msg[8:]
		case 5:
			if len(msg) < 4 {
				return errors.New("流量统计数据格式不对")
			}
			msg = msg[4:]
		default:
			return errors.New("流量统计数据格式不对")
		}
	}
	return nil
}
