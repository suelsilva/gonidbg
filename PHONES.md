# What confirms each phone

Every phone in `assets/devices` comes from the system that its maker published. This is what
else was looked at for each, and agrees with its file or is explained in the file's `about`:

| | What it is | What it confirms |
| --- | --- | --- |
| system | the maker's own system, unpacked, by `mkdevice -check` | properties, kernel, what an application cannot read, partitions, and where it has them the cores and the sensors |
| owner | deviceinfo.app: phones of this model, sent by their owners | chip, cores and speeds, screen, sensors with their names and makers |
| parts | Device Info HW: other phones of this model, sent by their owners | the parts of the sensors |
| Play | Google Play's catalogue of devices | number of the chip, `MemTotal`, screen and density |
| sheet | DeviceSpecifications | cores and speeds, memory, storage, screen, sensors |
| GSMArena | GSMArena | numbers of the model, chip, memory, screen, sensors |
| Anatel | the open data of Anatel, Brazil's regulator | that this exact number was approved for sale in Brazil |
| label | the regulatory labels in the maker's own system | the countries of this exact number |

GSMArena was asked for some only: it limits how much is read. For those approved in Brazil
the memory and the storage are of a version sold there, by its press, but for five that it
does not say: `poco-c71`, `poco-f8-pro`, `redmi-note-12-pro-5g`, `redmi-note-13-5g` and `redmi-note-13-pro-5g`.

| Phone | Number | Confirmed by |
| --- | --- | --- |
| `galaxy-a05s` | SM-A057F | system, owner, parts, sheet, GSMArena |
| `galaxy-a15-android15` | SM-A155F | system, owner, parts, Play, sheet, GSMArena |
| `galaxy-a15` | SM-A155F | system, owner, parts, Play, sheet, GSMArena |
| `galaxy-a16` | SM-A1660 | system, owner, Play, sheet |
| `galaxy-a24` | SM-A245F | system, owner, Play, sheet, GSMArena |
| `galaxy-a25` | SM-A256E | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `galaxy-a26-android15` | SM-A266B | system, owner, parts, sheet, GSMArena |
| `galaxy-a34-android15` | SM-A346E | system, owner, parts, Play, sheet, GSMArena |
| `galaxy-a34` | SM-A346E | system, owner, parts, Play, sheet, GSMArena |
| `galaxy-a36-android15` | SM-A366B | system, owner, parts, sheet, GSMArena |
| `galaxy-a52` | SM-A525F | system, owner, parts, Play, sheet |
| `galaxy-a52s` | SM-A528B | system, owner, parts, Play, sheet, Anatel |
| `galaxy-a54` | SM-A546B | system, owner, parts, Play, sheet, GSMArena |
| `galaxy-a55` | SM-A556E | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `galaxy-a72` | SM-A725F | system, owner, parts, Play, sheet |
| `galaxy-m14` | SM-M146B | system, owner, parts, sheet, Anatel |
| `galaxy-m35-android16` | SM-M356B | system, owner, parts, Play, sheet, Anatel |
| `galaxy-m54` | SM-M546B | system, owner, parts, Play, sheet, Anatel |
| `galaxy-s21-fe` | SM-G990E | system, owner, parts, Play, Anatel |
| `galaxy-s21-ultra` | SM-G998B | system, owner, parts, Play, sheet, Anatel |
| `galaxy-s21` | SM-G991B | system, owner, parts, Play, Anatel |
| `galaxy-s23-fe-android15` | SM-S711B | system, owner, parts, Play, sheet, Anatel |
| `galaxy-s23-fe` | SM-S711B | system, owner, parts, Play, sheet, Anatel |
| `galaxy-s23-plus` | SM-S916B | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `galaxy-s23-ultra-android15` | SM-S918B | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `galaxy-s23-ultra` | SM-S918B | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `galaxy-s23` | SM-S911B | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `galaxy-s24-android15` | SM-S921B | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `galaxy-s24-fe` | SM-S721B | system, owner, parts, Play, sheet, Anatel |
| `galaxy-s24-plus` | SM-S926B | system, owner, parts, Play, sheet, Anatel |
| `galaxy-s24-ultra-android15` | SM-S928B | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `galaxy-s24-ultra` | SM-S928B | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `galaxy-s24` | SM-S921B | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `galaxy-s25-android15` | SM-S931B | system, owner, parts, Anatel |
| `galaxy-s25-android16` | SM-S931B | system, owner, parts, Anatel |
| `galaxy-s25-edge-android16` | SM-S937B | system, owner, parts, Anatel |
| `galaxy-s25-plus-android16` | SM-S936B | system, owner, parts, Anatel |
| `galaxy-s25-ultra-android15` | SM-S938B | system, owner, parts, Anatel |
| `galaxy-s25-ultra-android16` | SM-S938B | system, owner, parts, Anatel |
| `galaxy-z-flip3` | SM-F711B | system, owner, Play, sheet, Anatel |
| `galaxy-z-flip5` | SM-F731B | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `galaxy-z-flip6` | SM-F741B | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `galaxy-z-fold3` | SM-F926B | system, owner, parts, Play, Anatel |
| `galaxy-z-fold5` | SM-F946B | system, owner, parts, Play, sheet, Anatel |
| `galaxy-z-fold6` | SM-F956B | system, owner, parts, Play, sheet, Anatel |
| `moto-g04` | XT2421-1 | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `moto-g06-android15` | XT2535-1 | system, owner, parts, Anatel |
| `moto-g15-android15` | XT2521-2 | system, owner, parts, sheet, Anatel |
| `moto-g17-android15` | XT2623-1 | system, owner, parts, sheet, Anatel |
| `moto-g34-android15` | XT2363-1 | system, owner, parts, sheet, Anatel, label |
| `moto-g34` | XT2363-1 | system, owner, parts, sheet, Anatel |
| `moto-g37-android16` | XT2625-13 | system, owner, parts, Anatel |
| `moto-g54-android15` | XT2343-1 | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `moto-g54` | XT2343-1 | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `moto-g55-android15` | XT2435-1 | system, parts, Play, Anatel, label |
| `moto-g67-android16` | XT2621-1 | system, parts, Anatel, label |
| `moto-g73` | XT2237-1 | system, owner, parts, Play, sheet, GSMArena, Anatel |
| `moto-g75-android15` | XT2437-1 | system, parts, Play, Anatel |
| `moto-g75-android16` | XT2437-1 | system, parts, Play, Anatel |
| `moto-g75` | XT2437-1 | system, parts, Play, Anatel |
| `moto-g84-android15` | XT2347-1 | system, owner, parts, Play, sheet, GSMArena, Anatel, label |
| `moto-g84` | XT2347-1 | system, owner, parts, Play, sheet, GSMArena, Anatel, label |
| `moto-g85-android15` | XT2427-1 | system, owner, parts, sheet, GSMArena, Anatel, label |
| `moto-g85-android16` | XT2427-1 | system, owner, parts, sheet, GSMArena, Anatel, label |
| `moto-g85` | XT2427-1 | system, owner, parts, sheet, GSMArena, Anatel, label |
| `motorola-edge-30-neo` | XT2245-1 | system, owner, parts, Play, Anatel, label |
| `motorola-edge-30-ultra` | XT2241-2 | system, owner, Play, sheet, Anatel, label |
| `motorola-edge-30` | XT2203-1 | system, parts, Play, Anatel, label |
| `motorola-edge-40-android15` | XT2303-2 | system, parts, Play, Anatel, label |
| `motorola-edge-50-fusion-android15` | XT2429-1 | system, owner, parts, Play, sheet, GSMArena, Anatel, label |
| `motorola-edge-50-fusion-android16` | XT2429-1 | system, owner, parts, Play, sheet, GSMArena, Anatel, label |
| `motorola-edge-50-fusion` | XT2429-1 | system, owner, parts, Play, sheet, GSMArena, Anatel, label |
| `motorola-edge-50-neo-android16` | XT2409-2 | system, parts, Play, Anatel, label |
| `motorola-edge-50-neo` | XT2409-2 | system, parts, Play, Anatel, label |
| `motorola-edge-50-pro-android15` | XT2403-2 | system, owner, parts, Play, sheet, GSMArena, Anatel, label |
| `motorola-edge-50-pro-android16` | XT2403-2 | system, owner, parts, Play, sheet, GSMArena, Anatel, label |
| `motorola-edge-50-pro` | XT2403-2 | system, owner, parts, Play, sheet, GSMArena, Anatel, label |
| `motorola-edge-50-ultra-android15` | XT2401-1 | system, owner, parts, Play, sheet, Anatel, label |
| `motorola-edge-50-ultra` | XT2401-1 | system, owner, parts, Play, sheet, Anatel, label |
| `motorola-edge-60-fusion-android15` | XT2503-1 | system, owner, parts, sheet, GSMArena, Anatel, label |
| `motorola-edge-60-pro-android16` | XT2507-1 | system, owner, parts, sheet, GSMArena, Anatel, label |
| `motorola-edge-70-android16` | XT2601-3 | system, owner, parts, sheet, Anatel, label |
| `motorola-edge-70-fusion-android16` | XT2605-3 | system, parts, Anatel, label |
| `motorola-razr-50-android15` | XT2453-1 | system, owner, Play, sheet, Anatel, label |
| `motorola-razr-50-ultra-android15` | XT2451-3 | system, owner, Play, sheet, Anatel, label |
| `motorola-razr-50-ultra` | XT2451-3 | system, owner, Play, sheet, Anatel, label |
| `motorola-razr-50` | XT2453-1 | system, owner, Play, sheet, Anatel, label |
| `motorola-razr-60-ultra-android15` | XT2551-6 | system, owner, parts, Anatel, label |
| `motorola-thinkphone-android16` | XT2309-2 | system, parts, Play, Anatel, label |
| `pixel-6-android15` | Pixel 6 | system, owner, parts, Play, sheet, GSMArena |
| `pixel-6-pro-android15` | Pixel 6 Pro | system, owner, parts, Play, sheet |
| `pixel-6` | Pixel 6 | system, owner, parts, Play, sheet, GSMArena |
| `pixel-6a-android15` | Pixel 6a | system, owner, parts, Play, sheet |
| `pixel-6a` | Pixel 6a | system, owner, parts, Play, sheet |
| `pixel-7-android15` | Pixel 7 | system, owner, parts, Play, sheet, GSMArena |
| `pixel-7-pro-android15` | Pixel 7 Pro | system, owner, parts, Play, sheet |
| `pixel-7-pro` | Pixel 7 Pro | system, owner, parts, Play, sheet |
| `pixel-7` | Pixel 7 | system, owner, parts, Play, sheet, GSMArena |
| `pixel-7a-android15` | Pixel 7a | system, owner, parts, Play, sheet, GSMArena |
| `pixel-7a` | Pixel 7a | system, owner, parts, Play, sheet, GSMArena |
| `pixel-8-android15` | Pixel 8 | system, owner, parts, Play, sheet |
| `pixel-8-pro-android15` | Pixel 8 Pro | system, owner, parts, Play, sheet |
| `pixel-8` | Pixel 8 | system, owner, parts, Play, sheet |
| `pixel-9-android15` | Pixel 9 | system, owner, parts, Play, sheet |
| `pixel-9-android16` | Pixel 9 | system, owner, parts, Play, sheet |
| `pixel-9-pro-android15` | Pixel 9 Pro | system, owner, parts, Play, sheet |
| `pixel-9-pro-xl-android15` | Pixel 9 Pro XL | system, owner, parts, Play, sheet |
| `pixel-9-pro-xl-android16` | Pixel 9 Pro XL | system, owner, parts, Play, sheet |
| `pixel-9a-android15` | Pixel 9a | system, owner, parts, sheet |
| `pixel-9a-android16` | Pixel 9a | system, owner, parts, sheet |
| `poco-c65-android15` | 2310FPCA4G | system, owner, parts, Play, sheet, Anatel |
| `poco-c65` | 2310FPCA4G | system, owner, parts, Play, sheet, Anatel |
| `poco-c71-android15` | 25028PC03G | system, owner, parts, sheet, Anatel |
| `poco-f5-android15` | 23049PCD8G | system, owner, parts, Play, sheet |
| `poco-f5-pro-android15` | 23013PC75G | system, owner, parts, Play, sheet |
| `poco-f5-pro` | 23013PC75G | system, owner, parts, Play, sheet |
| `poco-f5` | 23049PCD8G | system, owner, parts, Play, sheet |
| `poco-f6-android15` | 24069PC21G | system, owner, parts, Play, sheet |
| `poco-f6-android16` | 24069PC21G | system, owner, parts, Play, sheet |
| `poco-f6-pro-android15` | 23113RKC6G | system, owner, parts, Play, sheet |
| `poco-f6-pro` | 23113RKC6G | system, owner, parts, Play, sheet |
| `poco-f7-android15` | 25053PC47G | system, owner, parts, sheet |
| `poco-f7-android16` | 25053PC47G | system, owner, parts, sheet |
| `poco-f8-pro-android16` | 2510DPC44G | system, owner, parts, Anatel |
| `poco-m6-pro-android15` | 2312FPCA6G | system, owner, parts, Play, sheet |
| `poco-m6-pro` | 2312FPCA6G | system, owner, parts, Play, sheet |
| `poco-m7-android16` | 25062PC34G | system, owner, parts |
| `poco-x4-gt` | 22041216G | system, owner, parts, Play, sheet |
| `poco-x5` | 22111317PG | system, owner, parts, sheet, Anatel |
| `poco-x6-android15` | 23122PCD1G | system, owner, parts, Play, sheet, Anatel |
| `poco-x6-pro-android15` | 2311DRK48G | system, owner, parts, Play, sheet, Anatel |
| `poco-x6-pro` | 2311DRK48G | system, owner, parts, Play, sheet, Anatel |
| `poco-x6` | 23122PCD1G | system, owner, parts, Play, sheet, Anatel |
| `redmi-12-android15` | 23053RN02L | system, owner, parts, sheet |
| `redmi-12` | 23053RN02L | system, owner, parts, sheet |
| `redmi-12c` | 2212ARNC4L | system, owner, sheet, Anatel |
| `redmi-13-android15` | 24049RN28L | system, owner, sheet |
| `redmi-13` | 24049RN28L | system, owner, sheet |
| `redmi-13c-android15` | 23100RN82L | system, owner, parts, sheet, Anatel |
| `redmi-13c` | 23100RN82L | system, owner, parts, sheet, Anatel |
| `redmi-15-android16` | 25062RN2DL | system, owner, parts, sheet |
| `redmi-a3x` | 24044RN32L | system, owner, parts, sheet |
| `redmi-a5-android15` | 25028RN03L | system, owner, parts, sheet, Anatel |
| `redmi-note-12-5g` | 22111317G | system, owner, Anatel |
| `redmi-note-12-android15` | 23028RA60L | system, owner, parts, sheet, Anatel |
| `redmi-note-12-pro-5g` | 22101316G | system, owner, parts, Play, sheet, Anatel |
| `redmi-note-12` | 23028RA60L | system, owner, parts, sheet, Anatel |
| `redmi-note-12s-android15` | 2303ERA42L | system, owner, parts |
| `redmi-note-12s` | 2303ERA42L | system, owner, parts |
| `redmi-note-13-5g-android15` | 2312DRAABG | system, owner, parts, Play, sheet, Anatel |
| `redmi-note-13-5g` | 2312DRAABG | system, owner, parts, Play, sheet, Anatel |
| `redmi-note-13-android15` | 23129RA5FL | system, owner, parts, sheet, Anatel |
| `redmi-note-13-nfc-android15` | 23124RA7EO | system, owner, parts, Play, sheet |
| `redmi-note-13-pro-5g-android15` | 2312DRA50G | system, owner, parts, Play, sheet, Anatel |
| `redmi-note-13-pro-5g` | 2312DRA50G | system, owner, parts, Play, sheet, Anatel |
| `redmi-note-13-pro-android15` | 23117RA68G | system, owner, parts, Play, sheet |
| `redmi-note-13` | 23129RA5FL | system, owner, parts, sheet, Anatel |
| `redmi-note-14-pro` | 24116RACCG | system, owner, parts, Anatel |
| `xiaomi-12-android15` | 2201123G | system, owner, parts, Play, sheet, Anatel |
| `xiaomi-13-android15` | 2211133G | system, owner, parts, Play, sheet |
| `xiaomi-13-android16` | 2211133G | system, owner, parts, Play, sheet |
| `xiaomi-13-lite-android15` | 2210129SG | system, owner, parts, Play, Anatel |
| `xiaomi-13-lite` | 2210129SG | system, owner, parts, Play, Anatel |
| `xiaomi-13-ultra-android15` | 2304FPN6DG | system, owner, parts, Play, sheet |
| `xiaomi-13-ultra-android16` | 2304FPN6DG | system, owner, parts, Play, sheet |
| `xiaomi-13` | 2211133G | system, owner, parts, Play, sheet |
| `xiaomi-14-ultra-android15` | 24030PN60G | system, owner, parts, Play, sheet |
| `xiaomi-14-ultra` | 24030PN60G | system, owner, parts, Play, sheet |
| `xiaomi-14` | 23127PN0CG | system, owner, parts, Play, sheet |
| `xiaomi-14t` | 2406APNFAG | system, owner, parts, Play, Anatel |
| `xiaomi-15t-android15` | 25069PTEBG | system, owner, parts, Anatel |
