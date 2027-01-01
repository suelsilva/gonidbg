package emulator_test

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/suelsilva/gonidbg/emulator"
)

// The example of CONTAS.md.
func ExampleDeviceFor() {
	type Conta struct{ ID, Aparelho string }

	// Once, when the account is made: its name is what is kept.
	names := []string{"galaxy-a15", "galaxy-s24", "moto-g54", "moto-g84", "redmi-note-13"} // or KnownDevicesOf("BR")
	d, err := emulator.DeviceFor("0b9d1c52-6f0e-4a57-9c3e-000000000001", names)
	if err != nil {
		panic(err)
	}
	conta := Conta{"0b9d1c52-6f0e-4a57-9c3e-000000000001", d.Name}

	// From then on.
	if d, err = emulator.KnownDevice(conta.Aparelho); err != nil {
		panic(err)
	}
	e, err := emulator.New(emulator.Config{Device: d, Unit: conta.ID})
	if err != nil {
		panic(err)
	}
	defer e.Close()
	model, _ := e.GetProperty("ro.product.model")
	fmt.Println(conta.Aparelho, "-", model)
	// Output: moto-g84 - moto g84 5G
}

// What CONTAS.md says of every phone.
func TestAccountsDocument(t *testing.T) {
	b, err := os.ReadFile("../CONTAS.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"DeviceFor", "KnownDevicesOf", "KnownDevice", "Device.Name", "Config.Unit", "RandSeed", "persist.sys.timezone"} {
		if !strings.Contains(string(b), name) {
			t.Errorf("it does not speak of %s", name)
		}
	}
	for _, name := range emulator.KnownDevicesOf("BR") {
		d, err := emulator.KnownDevice(name)
		if err != nil {
			t.Fatal(err)
		}
		if zone := d.Properties["persist.sys.timezone"]; d.Name != name || zone != "America/Sao_Paulo" {
			t.Errorf("%s: %s, in %s", name, d.Name, zone)
		}
	}
}
