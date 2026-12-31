# Where the libraries of Android 14 come from

`android/sdk34` has files that the Android Open Source Project publishes already built,
as they are there: nothing was changed but the name of `libc++.so`, which is `libcpp.so`
here. Their licences are in `licenses/` and in the [NOTICE](../NOTICE); `gonidbg -licenses`
prints them.

- **The runtime** (libc, libm, libdl):
  [`prebuilts/runtime`](https://android.googlesource.com/platform/prebuilts/runtime/+/73ae8d42dd9d5845d7ff5d48cec1fa2baf64f108/mainline/runtime/apex/),
  of the branch `android14-release`, commit `73ae8d42dd9d`. They are inside of a
  package (a zip with an ext4 image in it). It is of April 2023, before Android 14 was
  final, and lacks a few functions of it, which `libcompat.so` has.
- **The others** (libcrypto, libssl, libc++, libz):
  [`prebuilts/vndk/v34`](https://android.googlesource.com/platform/prebuilts/vndk/v34/+/c8a125b446f5bb1e6a1ef0816f429f95508d74db/arm64/),
  commit `c8a125b446f5`.
- **liblog** is published only as a stub to link with, so it is Android 6's.

| Package | SHA-256 |
|---|---|
| `com.android.runtime-arm64.apex` | `ff417b36a48f2bd25dfcc99a576959dd70b625c958ca9cfffe8e417118738625` |
| `com.android.runtime-arm.apex` | `101689ef9ba686b997e322dd641f5beda6b864dfe3225f77e9a3e35289fd2793` |

| File | Origin | SHA-256 |
|---|---|---|
| `lib64/libc.so` | `lib64/bionic/libc.so` of `com.android.runtime-arm64.apex` | `2e02c1a766427e518aaaf7f0138fd80cc927f4e1f9a73e3c859a13985fa9c02d` |
| `lib64/libcpp.so` | `arm64/arch-arm64-armv8-a/shared/vndk-sp/libc++.so` | `3a21b0378c72b15c9efb5982b0afd7de79ff88870b0dfa01d0a40ab1740875dc` |
| `lib64/libcrypto.so` | `arm64/arch-arm64-armv8-a/shared/vndk-core/libcrypto.so` | `a089ce777ab85af0eb41e912bb48740b200a191d9cd7a74ea8b5c32e3be3e2be` |
| `lib64/libdl.so` | `lib64/bionic/libdl.so` of `com.android.runtime-arm64.apex` | `146669c99fef6efa03f133e61a5479d82c46592aaaf1b8e6ceeb7a5e4b135d76` |
| `lib64/liblog.so` | Android 6's, `sdk23/lib64/liblog.so` | `1556d7bd8629a12043d2385d83cb7ad16d3a17d20d28f8a9a87280b464ac7683` |
| `lib64/libm.so` | `lib64/bionic/libm.so` of `com.android.runtime-arm64.apex` | `d5348e97648de62112f1625a70e87a93771ba641d1ee0c3f61f47e0858dec1e8` |
| `lib64/libssl.so` | `arm64/arch-arm64-armv8-a/shared/vndk-core/libssl.so` | `98099d93f8898ea6128d58cb45aec81f779f1b6a98f78e8940db6fa4fb3b3964` |
| `lib64/libz.so` | `arm64/arch-arm64-armv8-a/shared/vndk-sp/libz.so` | `21a105970bb3d089f7362cea8b2faa4828d785299e4f258d3131afb568e4633f` |
| `lib/libc.so` | `lib/bionic/libc.so` of `com.android.runtime-arm.apex` | `59756c84d44375a73e23176d602fb4e07e56fbf62a4f3290dff8ff53a8ec9a6b` |
| `lib/libcpp.so` | `arm64/arch-arm-armv8-a/shared/vndk-sp/libc++.so` | `00bcebc49109476967567757ecef16e1598e3a6fc5e7d00d38d97077454e7443` |
| `lib/libcrypto.so` | `arm64/arch-arm-armv8-a/shared/vndk-core/libcrypto.so` | `a21bafc92f74cc5b628ecf27270e26b17506261deddeae116dabfc42f69e5594` |
| `lib/libdl.so` | `lib/bionic/libdl.so` of `com.android.runtime-arm.apex` | `6aa6593eeca5ebeefaa2ff45038eb00d9b75d88074724f296571f428d35c58bf` |
| `lib/liblog.so` | Android 6's, `sdk23/lib/liblog.so` | `a25b685f61c3a4de3a6580a4aa5d2315946e52b5b551ac4a78b8a54e2376c1f5` |
| `lib/libm.so` | `lib/bionic/libm.so` of `com.android.runtime-arm.apex` | `f99349432320e707ab374b4ad7e6f012094a93cf0e930c2cf3ded0fc4686db79` |
| `lib/libssl.so` | `arm64/arch-arm-armv8-a/shared/vndk-core/libssl.so` | `bf2a83a95d3ed4a4c44dcde1ebf8ffa3367f880d9451de047bfd8b4fa378010d` |
| `lib/libz.so` | `arm64/arch-arm-armv8-a/shared/vndk-sp/libz.so` | `46e580b79eb001205f364215896944ef3d275d4641b2dd7a8eaa21cf88c1cf69` |

# And those of Android 15 and 16

`android/sdk35` has libc, libm and libdl, for both versions: the Android Open Source
Project publishes the same package in the branches of the two,
[`prebuilts/runtime`](https://android.googlesource.com/platform/prebuilts/runtime/+/224a13857d4487d49ebd0456f990bd18735f3dae/mainline/runtime/apex/)
(commit `8aeb37cca394` of `android15-release` and `224a13857d44` of `android16-release`).
They are as they are there. It is older than either version: what each added to libc is in
`libcompat.so`, and what else is known to be other in them, `emulator/start.go` puts right.
The rest it takes from `android/sdk34`: Android 14 is the last whose `prebuilts/vndk` there is.

| Package | SHA-256 |
|---|---|
| `com.android.runtime-arm64.apex` | `83bf0dce249728dae48149b80d28b48115c54adad95a352120d58a6ac669d1fc` |
| `com.android.runtime-arm.apex` | `241c75aad360db80b64ac820bd309ec501d916d9299f44c16b3dfff936b9d359` |

| File | Origin | SHA-256 |
|---|---|---|
| `sdk35/lib64/libc.so` | `lib64/bionic/libc.so` of `com.android.runtime-arm64.apex` | `9f1f93bbd186af5c40a93f6ca4425bfdce82b7f3b9c730e59bb5c7fa598593cf` |
| `sdk35/lib64/libdl.so` | `lib64/bionic/libdl.so` of `com.android.runtime-arm64.apex` | `7e215e0e68372d779492438d1a8e0e53e63154812d506af830e6c3dbcaeb0607` |
| `sdk35/lib64/libm.so` | `lib64/bionic/libm.so` of `com.android.runtime-arm64.apex` | `74ec94e6aecf17ab8d56d2da151dd0756e21e8f53e567815cbf43c5266224c5b` |
| `sdk35/lib/libc.so` | `lib/bionic/libc.so` of `com.android.runtime-arm.apex` | `d01ef6f412ea4a3601d71c9549b101e386b5194a1ea3e4af26cafcf77abbc04e` |
| `sdk35/lib/libdl.so` | `lib/bionic/libdl.so` of `com.android.runtime-arm.apex` | `963ba50ae56c783ed48aa94f10715c9645f77a25931b43154c4964376a332dec` |
| `sdk35/lib/libm.so` | `lib/bionic/libm.so` of `com.android.runtime-arm.apex` | `f8925de773def62a9678d344bbcaf610d318622f3cc47827151bf2758903fc3f` |
