package condition

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"alertengine/app/market/indicator"
)

// operand is one side of a comparison.
type operand interface {
	value(Source) (float64, Status)
	label() string // empty for constants
}

// operandParsers maps the JSON key of an operand to its parser. To add an
// operand, write its type and add one entry here.
var operandParsers = map[string]func(raw json.RawMessage, path string, needs *Needs) (operand, error){
	"value":     parseConstant,
	"price":     parsePrice,
	"indicator": parseIndicator,
	"field":     parseField,
}

type constant float64

func (c constant) value(Source) (float64, Status) { return float64(c), Known }
func (constant) label() string                    { return "" }

func parseConstant(raw json.RawMessage, path string, _ *Needs) (operand, error) {
	var v *float64
	if err := json.Unmarshal(raw, &v); err != nil || v == nil {
		return nil, fmt.Errorf(`%s.value: must be a number, for example {"value": 1.085}`, path)
	}
	return constant(*v), nil
}

type price struct{}

func (price) value(s Source) (float64, Status) {
	v, ok := s.Price()
	return v, statusOf(ok)
}
func (price) label() string { return "price" }

func parsePrice(raw json.RawMessage, path string, _ *Needs) (operand, error) {
	var params map[string]any
	if err := json.Unmarshal(raw, &params); err != nil || len(params) != 0 {
		return nil, fmt.Errorf(`%s.price: must be an empty object: {"price": {}}`, path)
	}
	return price{}, nil
}

type indicatorOperand struct{ spec indicator.Spec }

func (o indicatorOperand) value(s Source) (float64, Status) {
	v, ok := s.Indicator(o.spec)
	return v, statusOf(ok)
}
func (o indicatorOperand) label() string { return o.spec.Label() }

type field string

func (f field) value(s Source) (float64, Status) { return s.Field(string(f)) }
func (f field) label() string                    { return string(f) }

// endpoints that field paths may read.
var fieldEndpoints = []string{
	"analyst_ratings", "balance_sheet", "cash_flow", "dividends", "earnings",
	"earnings_estimate", "eps_revisions", "eps_trend", "growth_estimates",
	"income_statement", "key_executives", "market_cap", "price_target",
	"profile", "recommendations", "revenue_estimate", "splits", "statistics",
}

func parseField(raw json.RawMessage, path string, needs *Needs) (operand, error) {
	var p string
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf(`%s.field: must be a string such as "statistics.valuations_metrics.trailing_pe"`, path)
	}
	endpoint, rest, _ := strings.Cut(p, ".")
	if !slices.Contains(fieldEndpoints, endpoint) || rest == "" {
		return nil, fmt.Errorf("%s.field: %q must be <endpoint>.<path>, endpoint one of %s",
			path, p, strings.Join(fieldEndpoints, ", "))
	}
	if !slices.Contains(needs.Fields, p) {
		needs.Fields = append(needs.Fields, p)
	}
	return field(p), nil
}

func statusOf(ok bool) Status {
	if ok {
		return Known
	}
	return Unknown
}

// intervals supported on the stream; indicator.Daily is handled separately.
var intervals = []string{"1min", "5min", "15min", "30min", "1h", indicator.Daily}

// remoteIndicators are computed by the data provider and only offered daily.
var remoteIndicators = []string{
	"ad", "adosc", "adx", "adxr", "apo", "aroon", "aroonosc", "atr", "avgprice",
	"beta", "bop", "cci", "ceil", "cmo", "coppock", "correl", "dema", "dx",
	"heikinashicandles", "hlc3", "ichimoku", "kama", "keltner", "kst",
	"linearreg", "ma", "mama", "mcginley_dynamic", "medprice", "mfi", "midpoint",
	"midprice", "minus_di", "minus_dm", "mom", "natr", "obv", "percent_b",
	"pivot_points_hl", "plus_di", "plus_dm", "ppo", "rocp", "rocr", "rocr100",
	"rvol", "sar", "sqrt", "stddev", "stoch", "stochf", "stochrsi",
	"supertrend", "t3ma", "tema", "trange", "trima", "tsf", "typprice",
	"ultosc", "var", "vwap", "wclprice", "willr", "wma",
}

const maxPeriod = 800

func parseIndicator(raw json.RawMessage, path string, needs *Needs) (operand, error) {
	path += ".indicator"
	var params map[string]any
	if err := json.Unmarshal(raw, &params); err != nil || params == nil {
		return nil, fmt.Errorf(`%s: must be an object such as {"name": "rsi", "interval": "5min", "time_period": 14}`, path)
	}
	name, _ := params["name"].(string)
	name = strings.ToLower(name)
	interval, _ := params["interval"].(string)
	if !slices.Contains(intervals, interval) {
		return nil, fmt.Errorf("%s.interval: unsupported interval %q, use one of %s",
			path, interval, strings.Join(intervals, ", "))
	}
	spec := indicator.Spec{Name: name, Interval: interval}
	var err error
	switch {
	case indicator.IsLocal(name):
		err = localSpec(&spec, params, path)
		// On daily candles the provider can compute what the engine cannot,
		// such as another series_type or moving average.
		if err != nil && interval == indicator.Daily && needsProvider(params) {
			spec = indicator.Spec{Name: name, Interval: interval, Output: indicator.Outputs(name)[0]}
			err = remoteSpec(&spec, params, path)
		}
	case !slices.Contains(remoteIndicators, name):
		err = fmt.Errorf("%s.name: unknown indicator %q, for example sma, ema, rsi, macd, bbands, roc", path, name)
	case interval != indicator.Daily:
		err = fmt.Errorf("%s.name: %q is only available with interval 1day; stream intervals support sma, ema, rsi, macd, bbands, roc", path, name)
	default:
		err = remoteSpec(&spec, params, path)
	}
	if err != nil {
		return nil, err
	}
	if !slices.Contains(needs.Indicators, spec) {
		needs.Indicators = append(needs.Indicators, spec)
	}
	return indicatorOperand{spec}, nil
}

func localSpec(spec *indicator.Spec, params map[string]any, path string) error {
	periods := map[string]*int{}
	switch spec.Name {
	case "sma", "ema", "roc":
		spec.Period = 9
		periods["time_period"] = &spec.Period
	case "rsi":
		spec.Period = 14
		periods["time_period"] = &spec.Period
	case "bbands":
		spec.Period, spec.SD = 20, 2
		periods["time_period"] = &spec.Period
	case "macd":
		spec.Fast, spec.Slow, spec.Signal = 12, 26, 9
		periods["fast_period"], periods["slow_period"], periods["signal_period"] = &spec.Fast, &spec.Slow, &spec.Signal
	}
	outputs := indicator.Outputs(spec.Name)
	spec.Output = outputs[0]
	for _, key := range slices.Sorted(maps.Keys(params)) {
		v := params[key]
		switch target, isPeriod := periods[key]; {
		case key == "name" || key == "interval":
		case isPeriod:
			n, ok := v.(float64)
			if !ok || n != float64(int(n)) || n < 1 || n > maxPeriod {
				return fmt.Errorf("%s.%s: must be a whole number from 1 to %d", path, key, maxPeriod)
			}
			*target = int(n)
		case key == "sd" && spec.Name == "bbands":
			n, ok := v.(float64)
			if !ok || n <= 0 {
				return fmt.Errorf("%s.sd: must be a positive number", path)
			}
			spec.SD = n
		case key == "output":
			s, _ := v.(string)
			if !slices.Contains(outputs, s) {
				return fmt.Errorf("%s.output: must be one of %s", path, strings.Join(outputs, ", "))
			}
			spec.Output = s
		case key == "series_type":
			if v != "close" {
				return fmt.Errorf(`%s.series_type: only "close" is supported`, path)
			}
		case key == "ma_type" && spec.Name == "bbands":
			if v != "SMA" {
				return fmt.Errorf(`%s.ma_type: only "SMA" is supported`, path)
			}
		default:
			return fmt.Errorf("%s.%s: unknown parameter for %s", path, key, spec.Name)
		}
	}
	return nil
}

func needsProvider(params map[string]any) bool {
	series, hasSeries := params["series_type"]
	average, hasAverage := params["ma_type"]
	return hasSeries && series != "close" || hasAverage && average != "SMA"
}

// remoteSpec passes the parameters through to the data provider.
func remoteSpec(spec *indicator.Spec, params map[string]any, path string) error {
	query := url.Values{}
	for key, v := range params {
		var text string
		switch t := v.(type) {
		case string:
			text = t
		case float64:
			text = strconv.FormatFloat(t, 'f', -1, 64)
		default:
			return fmt.Errorf("%s.%s: must be a string or a number", path, key)
		}
		switch key {
		case "name", "interval":
		case "output":
			if known := indicator.Outputs(spec.Name); known != nil && !slices.Contains(known, text) {
				return fmt.Errorf("%s.output: must be one of %s", path, strings.Join(known, ", "))
			}
			spec.Output = text
		case "apikey", "symbol", "outputsize", "order", "start_date", "end_date", "date", "format", "timezone":
			return fmt.Errorf("%s.%s: is set by the engine and cannot be given in a rule", path, key)
		default:
			query.Set(key, text)
		}
	}
	spec.Extra = query.Encode()
	return nil
}
