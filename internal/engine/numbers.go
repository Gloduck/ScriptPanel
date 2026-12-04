package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

var decimalText = regexp.MustCompile(`^[+-]?([0-9]+([.][0-9]*)?|[.][0-9]+)([eE][+-]?[0-9]+)?$`)

func parseDecimal(text string) (any, error) {
	text = strings.TrimSpace(text)
	if !decimalText.MatchString(text) {
		return nil, fmt.Errorf("toNumber 需要十进制数字文本")
	}
	if n, err := strconv.ParseInt(text, 10, 64); err == nil {
		return n, nil
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return nil, fmt.Errorf("toNumber 超出数值范围")
	}
	if !strings.ContainsAny(text, ".eE") {
		// 大于 int64 的整数仍沿用引擎的 json.Number，比较与输出保留所有数字。
		n, _ := new(big.Int).SetString(text, 10)
		return json.Number(n.String()), nil
	}
	return f, nil
}

func formatNumber(value any) (string, error) {
	if n, ok := value.(json.Number); ok {
		if !decimalText.MatchString(n.String()) {
			return "", fmt.Errorf("toString 需要有效数字")
		}
		return n.String(), nil
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(v.Uint(), 10), nil
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			return strconv.FormatFloat(f, 'g', -1, v.Type().Bits()), nil
		}
	}
	return "", fmt.Errorf("toString 需要有限数字")
}

func integerBase(value any) (int, bool) {
	n, ok := number(value)
	if !ok || n < 2 || n > 36 || math.Trunc(n) != n {
		return 0, false
	}
	if raw, ok := value.(json.Number); ok {
		// 原始 JSON 小数可能在转为 float64 时恰好舍入到整数。
		exact, ok := new(big.Rat).SetString(raw.String())
		if !ok || !exact.IsInt() {
			return 0, false
		}
	}
	return int(n), true
}

func convertBase(args []any) (any, error) {
	text, ok := args[0].(string)
	if !ok {
		return nil, fmt.Errorf("convertBase 的第一个参数需要整数文本")
	}
	from, fromOK := integerBase(args[1])
	to, toOK := integerBase(args[2])
	if !fromOK || !toOK {
		return nil, fmt.Errorf("convertBase 的进制必须是 2 至 36 的整数")
	}
	n, ok := new(big.Int).SetString(text, from)
	if !ok {
		return nil, fmt.Errorf("convertBase 的输入不是有效的 %d 进制整数", from)
	}
	return n.Text(to), nil
}
