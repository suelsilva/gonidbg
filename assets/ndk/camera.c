// libcamera2ndk.so: which cameras the phone has and what they are. There are no pictures:
// opening one is refused as Android refuses an application without the permission.
//
// Build, as android.c is, with -Wl,-soname,libcamera2ndk.so.
#include <camera/NdkCameraError.h>
#include <camera/NdkCameraMetadataTags.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define E __attribute__((visibility("default")))

struct traits { int32_t back, width, height; float focal, aperture; int32_t steady, light, turn; };
int __gonidbg_camera(int index, struct traits* out); // how many there are

typedef struct { int numCameras; const char** cameraIds; } IdList;
typedef struct { uint32_t tag; uint8_t type; uint32_t count; const void* data; } Entry;
typedef struct { struct traits t; uint8_t facing, light, steady[2]; int32_t size[2], turn; uint32_t tags[8]; } Metadata;

E void* ACameraManager_create(void) { return calloc(1, 16); }
E void ACameraManager_delete(void* m) { free(m); }

E int ACameraManager_getCameraIdList(void* m, IdList** out) {
    if (!m || !out) return ACAMERA_ERROR_INVALID_PARAMETER;
    int n = __gonidbg_camera(-1, NULL);
    IdList* l = calloc(1, sizeof *l);
    l->cameraIds = calloc(n ? n : 1, sizeof(char*));
    for (int i = 0; i < n; i++) {
        char* id = malloc(12);
        snprintf(id, 12, "%d", i);
        l->cameraIds[i] = id;
    }
    l->numCameras = n;
    *out = l;
    return ACAMERA_OK;
}
E void ACameraManager_deleteCameraIdList(IdList* l) {
    if (!l) return;
    for (int i = 0; i < l->numCameras; i++) free((void*)l->cameraIds[i]);
    free(l->cameraIds);
    free(l);
}

E int ACameraManager_getCameraCharacteristics(void* m, const char* id, Metadata** out) {
    if (!m || !id || !out) return ACAMERA_ERROR_INVALID_PARAMETER;
    char* end;
    long i = strtol(id, &end, 10);
    if (!*id || *end || i < 0 || i >= __gonidbg_camera(-1, NULL)) return ACAMERA_ERROR_INVALID_PARAMETER;
    Metadata* x = calloc(1, sizeof *x);
    __gonidbg_camera((int)i, &x->t);
    x->facing = x->t.back ? ACAMERA_LENS_FACING_BACK : ACAMERA_LENS_FACING_FRONT;
    x->light = x->t.light != 0, x->steady[1] = ACAMERA_LENS_OPTICAL_STABILIZATION_MODE_ON;
    x->size[0] = x->t.width, x->size[1] = x->t.height, x->turn = x->t.turn;
    static const uint32_t tags[] = {
        ACAMERA_FLASH_INFO_AVAILABLE, ACAMERA_LENS_FACING, ACAMERA_LENS_INFO_AVAILABLE_APERTURES, ACAMERA_LENS_INFO_AVAILABLE_FOCAL_LENGTHS,
        ACAMERA_LENS_INFO_AVAILABLE_OPTICAL_STABILIZATION, ACAMERA_SENSOR_ORIENTATION, ACAMERA_SENSOR_INFO_PIXEL_ARRAY_SIZE,
    };
    memcpy(x->tags, tags, sizeof tags);
    *out = x;
    return ACAMERA_OK;
}
E void ACameraMetadata_free(Metadata* x) { free(x); }
E Metadata* ACameraMetadata_copy(const Metadata* x) {
    Metadata* y = x ? malloc(sizeof *y) : NULL;
    if (y) *y = *x;
    return y;
}
E int ACameraMetadata_getAllTags(const Metadata* x, int32_t* n, const uint32_t** tags) {
    if (!x || !n || !tags) return ACAMERA_ERROR_INVALID_PARAMETER;
    *n = 7, *tags = x->tags;
    return ACAMERA_OK;
}
E int ACameraMetadata_getConstEntry(const Metadata* x, uint32_t tag, Entry* e) {
    enum { BYTE, INT32, FLOAT };
    if (!x || !e) return ACAMERA_ERROR_INVALID_PARAMETER;
#define GIVE(k, n, p) return *e = (Entry){tag, k, n, p}, ACAMERA_OK
    switch (tag) {
    case ACAMERA_FLASH_INFO_AVAILABLE: GIVE(BYTE, 1, &x->light);
    case ACAMERA_LENS_FACING: GIVE(BYTE, 1, &x->facing);
    case ACAMERA_LENS_INFO_AVAILABLE_APERTURES: GIVE(FLOAT, 1, &x->t.aperture);
    case ACAMERA_LENS_INFO_AVAILABLE_FOCAL_LENGTHS: GIVE(FLOAT, 1, &x->t.focal);
    case ACAMERA_LENS_INFO_AVAILABLE_OPTICAL_STABILIZATION: GIVE(BYTE, x->t.steady ? 2 : 1, x->steady);
    case ACAMERA_SENSOR_ORIENTATION: GIVE(INT32, 1, &x->turn);
    case ACAMERA_SENSOR_INFO_PIXEL_ARRAY_SIZE: GIVE(INT32, 2, x->size);
    }
    return ACAMERA_ERROR_METADATA_NOT_FOUND;
}

E int ACameraManager_registerAvailabilityCallback(void* m, const void* c) { return m && c ? ACAMERA_OK : ACAMERA_ERROR_INVALID_PARAMETER; }
E int ACameraManager_unregisterAvailabilityCallback(void* m, const void* c) { return m && c ? ACAMERA_OK : ACAMERA_ERROR_INVALID_PARAMETER; }
E int ACameraManager_openCamera(void* m, const char* id, const void* callbacks, void** out) {
    if (!m || !id || !callbacks || !out) return ACAMERA_ERROR_INVALID_PARAMETER;
    *out = NULL;
    return ACAMERA_ERROR_PERMISSION_DENIED;
}
