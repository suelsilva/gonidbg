package sotrace

import (
	"slices"
	"testing"
)

func TestOpenCalls(t *testing.T) {
	o := newOpenCalls()
	outer, inner := &openCall{sp: 0x200}, &openCall{sp: 0x100} // a mesma função, em dois níveis de recursão
	chain := &openCall{sp: 0x100}                              // inner terminou chamando esta: voltam juntas
	last := &openCall{sp: 0x300, outside: true}
	o.push(0x10, outer)
	o.push(0x10, inner)
	o.push(0x10, chain)
	o.push(0x99, last)

	if got := o.take(0x20, 0x100); got != nil {
		t.Errorf("nada volta para 0x20: %v", got)
	}
	if got := o.take(0x10, 0x100); !slices.Equal(got, []*openCall{inner, chain}) {
		t.Errorf("voltaram %v, queria a de dentro e a da cadeia", got)
	}
	if got := o.take(0x10, 0x100); got != nil {
		t.Errorf("voltaram duas vezes: %v", got)
	}
	if o.outside != 1 {
		t.Errorf("outside = %d", o.outside)
	}
	if got := o.takeAll(); !slices.Equal(got, []*openCall{outer, last}) || o.outside != 0 || len(o.byReturn) != 0 {
		t.Errorf("takeAll = %v, sobrou %+v", got, o)
	}
}
