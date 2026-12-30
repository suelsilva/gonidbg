package sotrace

import (
	"encoding/binary"
	"fmt"
	"math"
	"strings"
)

// O que a .so pergunta sobre os sensores e a tela pelas funções do NDK. Em args, além das letras de funcSpec: n é um
// sensor, mostrado pelo nome, e c são as duas letras que a função devolve ali. Em ret, n é um sensor e e, os eventos lidos.
var sensorFuncs = map[string]funcSpec{
	"ASensorManager_getInstance": {args: "", ret: 'x'}, "ASensorManager_getInstanceForPackage": {args: "s", ret: 'x'},
	"ASensorManager_getSensorList": {args: "", ret: 'i'}, "ASensorManager_getDynamicSensorList": {args: "", ret: 'l'},
	"ASensorManager_getDefaultSensor": {args: "_i", ret: 'n'}, "ASensorManager_getDefaultSensorEx": {args: "_ii", ret: 'n'},
	"ASensorManager_createEventQueue": {args: "__i", ret: 'x'}, "ASensorManager_destroyEventQueue": {args: "", ret: 'i'},
	"ASensorEventQueue_registerSensor": {args: "_ni", ret: 'i'}, "ASensorEventQueue_enableSensor": {args: "_n", ret: 'i'},
	"ASensorEventQueue_disableSensor": {args: "_n", ret: 'i'}, "ASensorEventQueue_setEventRate": {args: "_ni", ret: 'i'},
	"ASensorEventQueue_hasEvents": {args: "", ret: 'i'}, "ASensorEventQueue_getEvents": {args: "___", ret: 'e'},
	"ASensor_getName": {args: "n", ret: 's'}, "ASensor_getVendor": {args: "n", ret: 's'}, "ASensor_getStringType": {args: "n", ret: 's'},
	"ASensor_getType": {args: "n", ret: 'i'}, "ASensor_getResolution": {args: "n", ret: 'f'}, "ASensor_getMinDelay": {args: "n", ret: 'i'},
	"ASensor_getFifoMaxEventCount": {args: "n", ret: 'i'}, "ASensor_getFifoReservedEventCount": {args: "n", ret: 'i'},
	"ASensor_getReportingMode": {args: "n", ret: 'i'}, "ASensor_isWakeUpSensor": {args: "n", ret: 'i'}, "ASensor_getHandle": {args: "n", ret: 'i'},
	"ASensor_isDirectChannelTypeSupported": {args: "ni", ret: 'i'}, "ASensor_getHighestDirectReportRateLevel": {args: "n", ret: 'i'},
	"AConfiguration_fromAssetManager": {args: "", ret: 0}, "AConfiguration_getLanguage": {args: "_c", ret: 0}, "AConfiguration_getCountry": {args: "_c", ret: 0},
}

func init() {
	for _, field := range strings.Fields("Mcc Mnc Orientation Touchscreen Density Keyboard Navigation KeysHidden NavHidden SdkVersion ScreenSize ScreenLong" +
		" ScreenRound UiModeType UiModeNight ScreenWidthDp ScreenHeightDp SmallestScreenWidthDp LayoutDirection GrammaticalGender") {
		sensorFuncs["AConfiguration_get"+field] = funcSpec{ret: 'i'}
	}
	for name, f := range sensorFuncs {
		f.kind = KindSensor
		funcs[name] = f
	}
}

// describesDevice diz se o que a função devolveu é do aparelho que o emulador diz ser. O resto da lista de cada sensor
// (nome, fabricante, limites) fica só na seção dela, que seriam centenas de linhas repetidas.
func describesDevice(name string) bool {
	switch name {
	case "ASensorManager_getSensorList", "ASensorManager_getDefaultSensor", "ASensorManager_getDefaultSensorEx", "ASensorEventQueue_getEvents":
		return true
	}
	return strings.HasPrefix(name, "AConfiguration_get")
}

// sensorName é o nome de um ASensor, que começa pelo endereço dele.
func (t *Tracer) sensorName(p uint64) string {
	if p == 0 {
		return "nenhum"
	}
	if b, ok := t.mem(p, 8); ok {
		if s, ok := t.text(t.word(b)); ok {
			return quote(s)
		}
	}
	return fmt.Sprintf("0x%x", p)
}

// letters são as duas letras de um idioma ou país, que não terminam em zero.
func (t *Tracer) letters(p uint64) string {
	b, ok := t.mem(p, 2)
	if !ok {
		return fmt.Sprintf("0x%x", p)
	}
	return quote(strings.TrimRight(string(b), "\x00"))
}

// sensorValues é quantos números cada tipo de sensor mede; os que faltam medem três.
var sensorValues = map[int32]int{5: 1, 6: 1, 8: 1, 12: 1, 13: 1, 17: 1, 18: 1, 21: 1, 22: 1, 27: 1, 11: 5, 20: 5, 15: 4, 14: 6, 16: 6, 35: 6}

// events mostra os primeiros eventos lidos de uma fila de sensores (ASensorEvent, de 104 bytes).
func (t *Tracer) events(p uint64, n int64) string {
	const size, shown, stepCounter = 104, 3, 19
	if n <= 0 {
		return fmt.Sprint(n)
	}
	out := []string{fmt.Sprint(n)}
	for i := range min(n, shown) {
		b, ok := t.mem(p+uint64(i)*size, size)
		if !ok {
			break
		}
		typ := int32(binary.LittleEndian.Uint32(b[8:]))
		if typ == stepCounter {
			out = append(out, fmt.Sprintf("tipo %d: %d", typ, binary.LittleEndian.Uint64(b[24:])))
			continue
		}
		count, ok := sensorValues[typ]
		if !ok {
			count = 3
		}
		var values []string
		for k := range count {
			values = append(values, fmt.Sprint(math.Float32frombits(binary.LittleEndian.Uint32(b[24+4*k:]))))
		}
		out = append(out, fmt.Sprintf("tipo %d: %s", typ, strings.Join(values, " ")))
	}
	if n > shown {
		out = append(out, "...")
	}
	return strings.Join(out, ", ")
}
