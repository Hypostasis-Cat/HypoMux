package routing

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
)

type Backup struct {
	Rules      []Rule   `json:"rules"`
	MatchOrder []string `json:"match_order"`
}

// ParseBackup accepts older bare arrays and legacy field names. An explicit
// empty array is a valid draft. A missing or null one cannot mean "clear all".
func ParseBackup(data []byte) (Backup, error) {
	data = bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(data), []byte{0xef, 0xbb, 0xbf}))
	if !utf8.Valid(data) {
		return Backup{}, fmt.Errorf("规则文件必须为 UTF-8 编码")
	}
	var order []string
	raw := data
	if len(data) == 0 {
		return Backup{}, fmt.Errorf("规则文件为空")
	}
	if data[0] != '[' {
		envelope, err := jsonobject.FoldedFields(data)
		if err != nil {
			return Backup{}, fmt.Errorf("规则备份格式无效：%w", err)
		}
		var format string
		if value := envelope["format"]; value != nil && (json.Unmarshal(value, &format) != nil || format == "") {
			return Backup{}, fmt.Errorf("备份格式标识无效")
		}
		if format != "" && format != RoutingBackupFormat {
			return Backup{}, fmt.Errorf("不支持的备份格式：%s", format)
		}
		if format != "" || len(envelope["version"]) > 0 {
			var version int
			if err := json.Unmarshal(envelope["version"], &version); err != nil {
				var text string
				if json.Unmarshal(envelope["version"], &text) == nil {
					version, _ = strconv.Atoi(text)
				}
			}
			if version < 1 || version > RoutingBackupVersion {
				return Backup{}, fmt.Errorf("不支持的规则备份版本：%d", version)
			}
		}
		if len(envelope["match_order"]) > 0 && (json.Unmarshal(envelope["match_order"], &order) != nil || !ValidMatchOrder(order)) {
			return Backup{}, fmt.Errorf("备份匹配顺序无效")
		}
		raw = envelope["rules"]
		if len(raw) == 0 {
			raw = envelope["routing_rules"]
		} else if len(envelope["routing_rules"]) > 0 {
			return Backup{}, fmt.Errorf("备份包含两份规则，无法确定要导入的内容")
		}
		if len(raw) == 0 {
			return Backup{}, fmt.Errorf("规则文件必须包含 rules 数组")
		}
	}
	rules, err := ParseJSON(raw)
	if err != nil {
		return Backup{}, err
	}
	return Backup{Rules: rules, MatchOrder: MatchOrder(rules, order)}, nil
}

func EncodeBackup(rules []Rule, order []string, now time.Time) (string, error) {
	if !ValidMatchOrder(order) {
		return "", fmt.Errorf("匹配顺序无效")
	}
	normalized, err := NormalizeStrict(WithMatchOrder(rules, order))
	if err != nil {
		return "", err
	}
	payload := struct {
		Format     string `json:"format"`
		Version    int    `json:"version"`
		ExportedAt string `json:"exported_at"`
		Backup
	}{RoutingBackupFormat, RoutingBackupVersion, now.Format(time.RFC3339), Backup{Rules: normalized, MatchOrder: order}}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", fmt.Errorf("生成规则备份失败：%w", err)
	}
	return string(data), nil
}

func ParseJSON(data []byte) ([]Rule, error) {
	var entries []json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("规则必须是 JSON 数组：%w", err)
	}
	if entries == nil {
		return nil, fmt.Errorf("规则必须是 JSON 数组，清空规则请使用 []")
	}
	expanded := make([]Rule, 0, len(entries))
	for index, entry := range entries {
		rules, err := expandRoutingRule(entry)
		if err != nil {
			return nil, fmt.Errorf("第 %d 条规则无效：%w", index+1, err)
		}
		expanded = append(expanded, rules...)
	}
	return NormalizeStrict(expanded)
}
