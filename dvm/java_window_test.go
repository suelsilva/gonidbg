package dvm

import (
	"testing"
	"time"
)

func TestWindowClasses(t *testing.T) {
	j := java{t, NewVM()}
	id := [16]byte{0xed, 0xef, 0x8b, 0xa9, 0x79, 0xd6, 0x4a, 0xce, 0xa3, 0xc8, 0x27, 0xdc, 0xd5, 0x1d, 0x21, 0xed}
	j.vm.SetHost(Host{DRM: map[[16]byte]DRM{id: {Text: map[string]string{"vendor": "Somebody", "securityLevel": "L1"}, Bytes: map[string][]byte{"deviceUniqueId": {1, 2, 0xff}}}}})
	uuid := func(s string) any {
		return j.call(nil, "java/util/UUID->fromString("+tS+")Ljava/util/UUID;", s)
	}
	const D, clear = "android/media/MediaDrm", "e2719d58-a985-b3c9-781a-b030af78d30e"
	known := uuid("edef8ba9-79d6-4ace-a3c8-27dcd51d21ed")
	m := j.make(D, "(Ljava/util/UUID;)V", known)
	event := NewMotionEvent(j.vm, &MotionEvent{Action: 0x105, Source: 0x1002, XOffset: 10, Down: 1500 * time.Millisecond, Time: 2 * time.Second,
		Pointers: []Pointer{{ID: 3, X: 1, Y: 2, Pressure: 0.5}, {ID: 9, X: 11, Y: 12, Tool: 1}},
		History:  []MotionSample{{Time: 1750 * time.Millisecond, Pointers: []Pointer{{X: 5}, {X: 6, Y: 7}}}}})
	key := NewKeyEvent(j.vm, &KeyEvent{Action: 1, Key: 66, Down: time.Second})
	surface := NewSurface(j.vm, &Surface{Width: 1, Height: 1, Format: 1})
	const M, K = "android/view/MotionEvent->", "android/view/KeyEvent->"
	for _, c := range []struct {
		o    *Object
		sig  string
		args []any
		want string
	}{
		{nil, D + "->isCryptoSchemeSupported(Ljava/util/UUID;)Z", []any{known}, "true"},
		{nil, D + "->isCryptoSchemeSupported(Ljava/util/UUID;)Z", []any{uuid(clear)}, "false"},
		{m, D + "->getPropertyString(" + tS + ")" + tS, []any{"vendor"}, "Somebody"},
		{m, D + "->getPropertyByteArray(" + tS + ")[B", []any{"deviceUniqueId"}, "0102ff"},
		{m, D + "->getPropertyString(" + tS + ")" + tS, []any{"none"}, "!Failed to get property: Invalid parameter"},
		{m, D + "->getPropertyByteArray(" + tS + ")[B", []any{"none"}, "!Failed to get property"},
		{m, D + "->setPropertyString(" + tS + tS + ")V", []any{"securityLevel", "L3"}, ""},
		{m, D + "->getPropertyString(" + tS + ")" + tS, []any{"securityLevel"}, "L3"},
		{m, D + "->release()V", nil, ""},
		{m, D + "->getPropertyString(" + tS + ")" + tS, []any{"vendor"}, "!MediaDrm obj is null"},
		{event, M + "getAction()I", nil, "261"},
		{event, M + "getActionMasked()I", nil, "5"},
		{event, M + "getActionIndex()I", nil, "1"},
		{event, M + "getPointerCount()I", nil, "2"},
		{event, M + "getX()F", nil, "1.0"},
		{event, M + "getX(I)F", []any{1}, "11.0"},
		{event, M + "getRawX()F", nil, "-9.0"},
		{event, M + "getRawY()F", nil, "2.0"},
		{event, M + "getPressure()F", nil, "0.5"},
		{event, M + "getPointerId(I)I", []any{1}, "9"},
		{event, M + "getToolType(I)I", []any{1}, "1"},
		{event, M + "findPointerIndex(I)I", []any{9}, "1"},
		{event, M + "findPointerIndex(I)I", []any{1}, "-1"},
		{event, M + "getX(I)F", []any{2}, "!pointerIndex out of range"},
		{event, M + "getHistorySize()I", nil, "1"},
		{event, M + "getHistoricalX(I)F", []any{0}, "5.0"},
		{event, M + "getHistoricalY(II)F", []any{1, 0}, "7.0"},
		{event, M + "getHistoricalX(I)F", []any{1}, "!historyPos out of range"},
		{event, M + "getHistoricalEventTime(I)J", []any{0}, "1750"},
		{event, M + "getDownTime()J", nil, "1500"},
		{event, M + "getEventTime()J", nil, "2000"},
		{event, M + "getSource()I", nil, "4098"},
		{key, K + "getKeyCode()I", nil, "66"},
		{key, K + "getAction()I", nil, "1"},
		{key, K + "getDownTime()J", nil, "1000"},
		{surface, "android/view/Surface->isValid()Z", nil, "true"},
		{surface, "android/view/Surface->release()V", nil, ""},
		{surface, "android/view/Surface->isValid()Z", nil, "false"},
	} {
		if got := j.show(j.call(c.o, c.sig, c.args...)); got != c.want && c.want != "" { // nothing comes of a void
			t.Errorf("%s %v: %s, want %s", c.sig, c.args, got, c.want)
		}
	}
	plain := java{t, NewVM()} // which has what every Android has
	if got := plain.show(plain.call(plain.make(D, "(Ljava/util/UUID;)V", uuid(clear)), D+"->getPropertyString("+tS+")"+tS, "description")); got != "ClearKey CDM" {
		t.Error(got)
	}
	if got := plain.show(plain.call(nil, D+"-><init>(Ljava/util/UUID;)V", known)); got != "!Failed to instantiate drm object." {
		t.Error(got)
	}
}
