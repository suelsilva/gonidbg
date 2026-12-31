package dvm

import "testing"

// What Java is told of the features, of the cameras and of the codecs, and that it is left
// without an answer where the device says nothing.
func TestMedia(t *testing.T) {
	const (
		ctxClass, PK, CA, CC = "android/content/Context->", "android/content/pm/PackageManager->", "android/hardware/camera2/CameraManager->", "android/hardware/camera2/CameraCharacteristics->"
		ML, MI               = "android/media/MediaCodecList->", "android/media/MediaCodecInfo->"
	)
	features := map[string]int32{"android.hardware.wifi": 0, "android.hardware.vulkan.version": 0x403000}
	cameras := []Camera{{Width: 4080, Height: 3072, Focal: 6.5, Aperture: 1.8, OIS: true, Flash: true}, {Front: true, Width: 3264, Height: 2448, Focal: 3, Aperture: 2.2}}
	codecs := []Codec{{Name: "c2.qti.avc.encoder", Encoder: true, Types: []string{"video/avc"}}, {Name: "c2.android.mp3.decoder", Types: []string{"audio/mpeg"}, Aliases: []string{"OMX.google.mp3.decoder"}}, {Name: "c2.qti.avc.decoder.secure", Types: []string{"video/avc"}}}
	j := java{t, NewVM()}
	j.vm.SetHost(Host{API: 34, Features: func() map[string]int32 { return features }, Cameras: func() []Camera { return cameras }, Codecs: func() []Codec { return codecs },
		Property: func(n string) (string, bool) { return "196610", n == "ro.opengles.version" }})
	ctx := j.vm.Application()
	is := func(o *Object, sig string, want any, args ...any) {
		t.Helper()
		if got := j.call(o, sig, args...); got != want {
			t.Errorf("%s of %v: %v, want %v", sig, args, got, want)
		}
	}
	service := func(name string) *Object {
		return j.call(ctx, ctxClass+"getSystemService("+tS+")Ljava/lang/Object;", name).(*Object)
	}
	pm := j.call(ctx, ctxClass+"getPackageManager()Landroid/content/pm/PackageManager;").(*Object)
	is(pm, PK+"hasSystemFeature("+tS+")Z", true, "android.hardware.wifi")
	is(pm, PK+"hasSystemFeature("+tS+")Z", false, "android.hardware.nfc")
	is(pm, PK+"hasSystemFeature("+tS+"I)Z", true, "android.hardware.vulkan.version", 0x403000)
	is(pm, PK+"hasSystemFeature("+tS+"I)Z", false, "android.hardware.vulkan.version", 0x404000)
	all := j.call(pm, PK+"getSystemAvailableFeatures()[Landroid/content/pm/FeatureInfo;").(*Object).Value.([]*Object)
	if len(all) != 3 {
		t.Fatal(len(all))
	}
	if v, ok := j.vm.JavaField(all[2], "android/content/pm/FeatureInfo->reqGlEsVersion:I"); !ok || v != int32(0x30002) {
		t.Error(v)
	}
	conf := j.call(service("activity"), "android/app/ActivityManager->getDeviceConfigurationInfo()Landroid/content/pm/ConfigurationInfo;").(*Object)
	if s := j.show(j.call(conf, "android/content/pm/ConfigurationInfo->getGlEsVersion()"+tS)); s != "3.2" {
		t.Error(s)
	}

	manager := service("camera")
	if ids := j.call(manager, CA+"getCameraIdList()["+tS).(*Object).Value.([]*Object); len(ids) != 2 || ids[1].Value != "1" {
		t.Error(ids)
	}
	of := func(id string) *Object {
		return j.call(manager, CA+"getCameraCharacteristics("+tS+")Landroid/hardware/camera2/CameraCharacteristics;", id).(*Object)
	}
	get := func(o *Object, key string) any {
		t.Helper()
		k, ok := j.vm.JavaField(nil, "android/hardware/camera2/CameraCharacteristics->"+key+":Landroid/hardware/camera2/CameraCharacteristics$Key;")
		if !ok {
			t.Fatal("there is no key ", key)
		}
		v, _ := j.call(o, CC+"get(Landroid/hardware/camera2/CameraCharacteristics$Key;)Ljava/lang/Object;", k).(*Object)
		if v == nil {
			return nil
		}
		return v.Value
	}
	back, front := of("0"), of("1")
	for _, x := range []struct {
		o    *Object
		key  string
		want any
	}{{back, "LENS_FACING", int32(1)}, {front, "LENS_FACING", int32(0)}, {back, "SENSOR_ORIENTATION", int32(90)}, {front, "SENSOR_ORIENTATION", int32(270)},
		{back, "FLASH_INFO_AVAILABLE", true}, {front, "FLASH_INFO_AVAILABLE", false}, {back, "SENSOR_INFO_PIXEL_ARRAY_SIZE", size{4080, 3072}}} {
		if got := get(x.o, x.key); got != x.want {
			t.Errorf("%s: %v, want %v", x.key, got, x.want)
		}
	}
	if f := get(back, "LENS_INFO_AVAILABLE_FOCAL_LENGTHS").([]float32); len(f) != 1 || f[0] != 6.5 {
		t.Error(f)
	}

	list := j.make("android/media/MediaCodecList", "(I)V", 0)
	infos := j.call(list, ML+"getCodecInfos()[Landroid/media/MediaCodecInfo;").(*Object).Value.([]*Object)
	if len(infos) != 3 { // the second is there twice, and the secure one is not
		t.Fatal(len(infos))
	}
	is(infos[0], MI+"isEncoder()Z", true)
	is(infos[0], MI+"isHardwareAccelerated()Z", true)
	is(infos[1], MI+"isSoftwareOnly()Z", true)
	is(infos[1], MI+"isVendor()Z", false)
	if s := j.show(j.call(infos[1], MI+"getName()"+tS)); s != "c2.android.mp3.decoder" {
		t.Error(s)
	}
	is(infos[1], MI+"isAlias()Z", false)
	is(infos[2], MI+"isAlias()Z", true)
	if s, of := j.show(j.call(infos[2], MI+"getName()"+tS)), j.show(j.call(infos[2], MI+"getCanonicalName()"+tS)); s != "OMX.google.mp3.decoder" || of != "c2.android.mp3.decoder" {
		t.Error(s, of)
	}
	if all := j.call(j.make("android/media/MediaCodecList", "(I)V", 1), ML+"getCodecInfos()[Landroid/media/MediaCodecInfo;").(*Object).Value.([]*Object); len(all) != 4 {
		t.Error(len(all))
	}
}
