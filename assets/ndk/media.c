// libmediandk.so: the formats, the images and the DRM of the NDK, for the emulator. There
// are no codecs and nothing that reads or writes files of media: they answer as Android does
// where there is no codec or the file is not one. Compiled as android.c is, with -landroid.
#include <errno.h>
#include <pthread.h>
#include <stdarg.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/types.h>
#include <time.h>

#define E __attribute__((visibility("default")))
typedef int32_t media_status_t;
enum {
    OK = 0, UNKNOWN = -10000, MALFORMED = -10001, UNSUPPORTED = -10002, INVALID_OBJECT = -10003, INVALID_PARAMETER = -10004, INVALID_OPERATION = -10005,
    NOT_PROVISIONED = -20001, SESSION_NOT_OPENED = -20005,
    NO_BUFFER = -30001, MAX_IMAGES = -30002,
};

// ---- formats -------------------------------------------------------------------

enum kind { INT32, INT64, FLOAT, DOUBLE, SIZE, STRING, BUFFER, RECT };
struct entry {
    char* name;
    enum kind kind;
    union { int32_t i; int64_t l; float f; double d; size_t z; int32_t r[4]; } v;
    void* data;  // of a string or a buffer, of v.z bytes
};
typedef struct AMediaFormat {
    struct entry* all;
    int n;
    char* text;
} AMediaFormat;

E AMediaFormat* AMediaFormat_new(void) { return calloc(1, sizeof(AMediaFormat)); }
E void AMediaFormat_clear(AMediaFormat* f) {
    for (int i = 0; i < f->n; i++) free(f->all[i].name), free(f->all[i].data);
    free(f->all);
    f->all = NULL, f->n = 0;
}
E media_status_t AMediaFormat_delete(AMediaFormat* f) {
    if (f) AMediaFormat_clear(f), free(f->text), free(f);
    return OK;
}
static struct entry* find(AMediaFormat* f, const char* name, enum kind kind) {
    for (int i = 0; i < f->n; i++)
        if (!strcmp(f->all[i].name, name)) return f->all[i].kind == kind ? &f->all[i] : NULL;
    return NULL;
}
static struct entry* put(AMediaFormat* f, const char* name, enum kind kind) {
    int i = 0;
    while (i < f->n && strcmp(f->all[i].name, name)) i++;
    if (i == f->n) {
        f->all = realloc(f->all, ++f->n * sizeof *f->all);
        f->all[i] = (struct entry){.name = strdup(name)};
    }
    free(f->all[i].data);
    f->all[i].data = NULL, f->all[i].kind = kind;
    return &f->all[i];
}
#define VALUE(name, kind, type, field)                                                                      \
    E void AMediaFormat_set##name(AMediaFormat* f, const char* n, type v) { put(f, n, kind)->v.field = v; } \
    E bool AMediaFormat_get##name(AMediaFormat* f, const char* n, type* out) {                              \
        struct entry* e = find(f, n, kind);                                                                 \
        if (e) *out = e->v.field;                                                                           \
        return e;                                                                                           \
    }
VALUE(Int32, INT32, int32_t, i)
VALUE(Int64, INT64, int64_t, l)
VALUE(Float, FLOAT, float, f)
VALUE(Double, DOUBLE, double, d)
VALUE(Size, SIZE, size_t, z)
static void put_data(AMediaFormat* f, const char* name, enum kind kind, const void* data, size_t size) {
    void* copy = malloc(size + 1);
    memcpy(copy, data, size);
    ((char*)copy)[size] = 0;
    struct entry* e = put(f, name, kind);
    e->data = copy, e->v.z = size;
}
E void AMediaFormat_setString(AMediaFormat* f, const char* name, const char* v) { put_data(f, name, STRING, v, strlen(v)); }
E void AMediaFormat_setBuffer(AMediaFormat* f, const char* name, const void* data, size_t size) { put_data(f, name, BUFFER, data, size); }
E bool AMediaFormat_getString(AMediaFormat* f, const char* name, const char** out) {
    struct entry* e = find(f, name, STRING);
    if (e) *out = e->data;
    return e;
}
E bool AMediaFormat_getBuffer(AMediaFormat* f, const char* name, void** data, size_t* size) {
    struct entry* e = find(f, name, BUFFER);
    if (e) *data = e->data, *size = e->v.z;
    return e;
}
E void AMediaFormat_setRect(AMediaFormat* f, const char* name, int32_t l, int32_t t, int32_t r, int32_t b) {
    memcpy(put(f, name, RECT)->v.r, (int32_t[]){l, t, r, b}, 16);
}
E bool AMediaFormat_getRect(AMediaFormat* f, const char* name, int32_t* l, int32_t* t, int32_t* r, int32_t* b) {
    struct entry* e = find(f, name, RECT);
    if (!e) return false;
    if (l) *l = e->v.r[0];
    if (t) *t = e->v.r[1];
    if (r) *r = e->v.r[2];
    if (b) *b = e->v.r[3];
    return true;
}
E media_status_t AMediaFormat_copy(AMediaFormat* to, AMediaFormat* from) {
    if (!to || !from) return INVALID_PARAMETER;
    if (to == from) return OK;
    AMediaFormat_clear(to);
    for (int i = 0; i < from->n; i++) {
        struct entry* e = &from->all[i];
        if (e->data) put_data(to, e->name, e->kind, e->data, e->v.z);
        else put(to, e->name, e->kind)->v = e->v;
    }
    return OK;
}
static void add(char** text, const char* format, ...) {
    va_list a;
    char *more, *all;
    va_start(a, format);
    vasprintf(&more, format, a);
    va_end(a);
    asprintf(&all, "%s%s", *text, more);
    free(*text), free(more);
    *text = all;
}
E const char* AMediaFormat_toString(AMediaFormat* f) {
    char* t = strdup("");
    for (int i = 0; i < f->n; i++) {
        struct entry* e = &f->all[i];
        add(&t, "%s%s: ", i ? ", " : "", e->name);
        switch (e->kind) {
            case INT32: add(&t, "int32(%d)", e->v.i); break;
            case INT64: add(&t, "int64(%lld)", (long long)e->v.l); break;
            case FLOAT: add(&t, "float(%f)", e->v.f); break;
            case DOUBLE: add(&t, "double(%f)", e->v.d); break;
            case SIZE: add(&t, "size_t(%zu)", e->v.z); break;
            case STRING: add(&t, "string(%s)", (char*)e->data); break;
            case BUFFER: add(&t, "data"); break;
            case RECT: add(&t, "Rect(%d, %d, %d, %d)", e->v.r[0], e->v.r[1], e->v.r[2], e->v.r[3]); break;
        }
    }
    add(&t, "}");  // Android opens none
    free(f->text);
    return f->text = t;
}

// The names of what a format has, from Android 14.
E const char* AMEDIAFORMAT_KEY_AAC_DRC_ATTENUATION_FACTOR = "aac-drc-cut-level";
E const char* AMEDIAFORMAT_KEY_AAC_DRC_BOOST_FACTOR = "aac-drc-boost-level";
E const char* AMEDIAFORMAT_KEY_AAC_DRC_HEAVY_COMPRESSION = "aac-drc-heavy-compression";
E const char* AMEDIAFORMAT_KEY_AAC_DRC_TARGET_REFERENCE_LEVEL = "aac-target-ref-level";
E const char* AMEDIAFORMAT_KEY_AAC_ENCODED_TARGET_LEVEL = "aac-encoded-target-level";
E const char* AMEDIAFORMAT_KEY_AAC_MAX_OUTPUT_CHANNEL_COUNT = "aac-max-output-channel_count";
E const char* AMEDIAFORMAT_KEY_AAC_PROFILE = "aac-profile";
E const char* AMEDIAFORMAT_KEY_AAC_SBR_MODE = "aac-sbr-mode";
E const char* AMEDIAFORMAT_KEY_ALBUM = "album";
E const char* AMEDIAFORMAT_KEY_ALBUMART = "albumart";
E const char* AMEDIAFORMAT_KEY_ALBUMARTIST = "albumartist";
E const char* AMEDIAFORMAT_KEY_ALLOW_FRAME_DROP = "allow-frame-drop";
E const char* AMEDIAFORMAT_KEY_ARTIST = "artist";
E const char* AMEDIAFORMAT_KEY_AUDIO_PRESENTATION_INFO = "audio-presentation-info";
E const char* AMEDIAFORMAT_KEY_AUDIO_PRESENTATION_PRESENTATION_ID = "audio-presentation-presentation-id";
E const char* AMEDIAFORMAT_KEY_AUDIO_PRESENTATION_PROGRAM_ID = "audio-presentation-program-id";
E const char* AMEDIAFORMAT_KEY_AUDIO_SESSION_ID = "audio-session-id";
E const char* AMEDIAFORMAT_KEY_AUTHOR = "author";
E const char* AMEDIAFORMAT_KEY_BITRATE_MODE = "bitrate-mode";
E const char* AMEDIAFORMAT_KEY_BIT_RATE = "bitrate";
E const char* AMEDIAFORMAT_KEY_BITS_PER_SAMPLE = "bits-per-sample";
E const char* AMEDIAFORMAT_KEY_CAPTURE_RATE = "capture-rate";
E const char* AMEDIAFORMAT_KEY_CDTRACKNUMBER = "cdtracknum";
E const char* AMEDIAFORMAT_KEY_CHANNEL_COUNT = "channel-count";
E const char* AMEDIAFORMAT_KEY_CHANNEL_MASK = "channel-mask";
E const char* AMEDIAFORMAT_KEY_COLOR_FORMAT = "color-format";
E const char* AMEDIAFORMAT_KEY_COLOR_RANGE = "color-range";
E const char* AMEDIAFORMAT_KEY_COLOR_STANDARD = "color-standard";
E const char* AMEDIAFORMAT_KEY_COLOR_TRANSFER = "color-transfer";
E const char* AMEDIAFORMAT_KEY_COMPILATION = "compilation";
E const char* AMEDIAFORMAT_KEY_COMPLEXITY = "complexity";
E const char* AMEDIAFORMAT_KEY_COMPOSER = "composer";
E const char* AMEDIAFORMAT_KEY_CREATE_INPUT_SURFACE_SUSPENDED = "create-input-buffers-suspended";
E const char* AMEDIAFORMAT_KEY_CRYPTO_DEFAULT_IV_SIZE = "crypto-default-iv-size";
E const char* AMEDIAFORMAT_KEY_CRYPTO_ENCRYPTED_BYTE_BLOCK = "crypto-encrypted-byte-block";
E const char* AMEDIAFORMAT_KEY_CRYPTO_ENCRYPTED_SIZES = "crypto-encrypted-sizes";
E const char* AMEDIAFORMAT_KEY_CRYPTO_IV = "crypto-iv";
E const char* AMEDIAFORMAT_KEY_CRYPTO_KEY = "crypto-key";
E const char* AMEDIAFORMAT_KEY_CRYPTO_MODE = "crypto-mode";
E const char* AMEDIAFORMAT_KEY_CRYPTO_PLAIN_SIZES = "crypto-plain-sizes";
E const char* AMEDIAFORMAT_KEY_CRYPTO_SKIP_BYTE_BLOCK = "crypto-skip-byte-block";
E const char* AMEDIAFORMAT_KEY_CSD = "csd";
E const char* AMEDIAFORMAT_KEY_CSD_0 = "csd-0";
E const char* AMEDIAFORMAT_KEY_CSD_1 = "csd-1";
E const char* AMEDIAFORMAT_KEY_CSD_2 = "csd-2";
E const char* AMEDIAFORMAT_KEY_CSD_AVC = "csd-avc";
E const char* AMEDIAFORMAT_KEY_CSD_HEVC = "csd-hevc";
E const char* AMEDIAFORMAT_KEY_D263 = "d263";
E const char* AMEDIAFORMAT_KEY_DATE = "date";
E const char* AMEDIAFORMAT_KEY_DISCNUMBER = "discnum";
E const char* AMEDIAFORMAT_KEY_DISPLAY_CROP = "crop";
E const char* AMEDIAFORMAT_KEY_DISPLAY_HEIGHT = "display-height";
E const char* AMEDIAFORMAT_KEY_DISPLAY_WIDTH = "display-width";
E const char* AMEDIAFORMAT_KEY_DURATION = "durationUs";
E const char* AMEDIAFORMAT_KEY_ENCODER_DELAY = "encoder-delay";
E const char* AMEDIAFORMAT_KEY_ENCODER_PADDING = "encoder-padding";
E const char* AMEDIAFORMAT_KEY_ESDS = "esds";
E const char* AMEDIAFORMAT_KEY_EXIF_OFFSET = "exif-offset";
E const char* AMEDIAFORMAT_KEY_EXIF_SIZE = "exif-size";
E const char* AMEDIAFORMAT_KEY_FLAC_COMPRESSION_LEVEL = "flac-compression-level";
E const char* AMEDIAFORMAT_KEY_FRAME_COUNT = "frame-count";
E const char* AMEDIAFORMAT_KEY_FRAME_RATE = "frame-rate";
E const char* AMEDIAFORMAT_KEY_GENRE = "genre";
E const char* AMEDIAFORMAT_KEY_GRID_COLUMNS = "grid-cols";
E const char* AMEDIAFORMAT_KEY_GRID_ROWS = "grid-rows";
E const char* AMEDIAFORMAT_KEY_HAPTIC_CHANNEL_COUNT = "haptic-channel-count";
E const char* AMEDIAFORMAT_KEY_HDR_STATIC_INFO = "hdr-static-info";
E const char* AMEDIAFORMAT_KEY_HDR10_PLUS_INFO = "hdr10-plus-info";
E const char* AMEDIAFORMAT_KEY_HEIGHT = "height";
E const char* AMEDIAFORMAT_KEY_ICC_PROFILE = "icc-profile";
E const char* AMEDIAFORMAT_KEY_INTRA_REFRESH_PERIOD = "intra-refresh-period";
E const char* AMEDIAFORMAT_KEY_IS_ADTS = "is-adts";
E const char* AMEDIAFORMAT_KEY_IS_AUTOSELECT = "is-autoselect";
E const char* AMEDIAFORMAT_KEY_IS_DEFAULT = "is-default";
E const char* AMEDIAFORMAT_KEY_IS_FORCED_SUBTITLE = "is-forced-subtitle";
E const char* AMEDIAFORMAT_KEY_IS_SYNC_FRAME = "is-sync-frame";
E const char* AMEDIAFORMAT_KEY_I_FRAME_INTERVAL = "i-frame-interval";
E const char* AMEDIAFORMAT_KEY_LANGUAGE = "language";
E const char* AMEDIAFORMAT_KEY_LAST_SAMPLE_INDEX_IN_CHUNK = "last-sample-index-in-chunk";
E const char* AMEDIAFORMAT_KEY_LATENCY = "latency";
E const char* AMEDIAFORMAT_KEY_LEVEL = "level";
E const char* AMEDIAFORMAT_KEY_LOCATION = "location";
E const char* AMEDIAFORMAT_KEY_LOOP = "loop";
E const char* AMEDIAFORMAT_KEY_LOW_LATENCY = "low-latency";
E const char* AMEDIAFORMAT_KEY_LYRICIST = "lyricist";
E const char* AMEDIAFORMAT_KEY_MANUFACTURER = "manufacturer";
E const char* AMEDIAFORMAT_KEY_MAX_BIT_RATE = "max-bitrate";
E const char* AMEDIAFORMAT_KEY_MAX_B_FRAMES = "max-bframes";
E const char* AMEDIAFORMAT_KEY_MAX_FPS_TO_ENCODER = "max-fps-to-encoder";
E const char* AMEDIAFORMAT_KEY_MAX_HEIGHT = "max-height";
E const char* AMEDIAFORMAT_KEY_MAX_INPUT_SIZE = "max-input-size";
E const char* AMEDIAFORMAT_KEY_MAX_PTS_GAP_TO_ENCODER = "max-pts-gap-to-encoder";
E const char* AMEDIAFORMAT_KEY_MAX_WIDTH = "max-width";
E const char* AMEDIAFORMAT_KEY_MIME = "mime";
E const char* AMEDIAFORMAT_KEY_MPEG_USER_DATA = "mpeg-user-data";
E const char* AMEDIAFORMAT_KEY_MPEG2_STREAM_HEADER = "mpeg2-stream-header";
E const char* AMEDIAFORMAT_KEY_MPEGH_COMPATIBLE_SETS = "mpegh-compatible-sets";
E const char* AMEDIAFORMAT_KEY_MPEGH_PROFILE_LEVEL_INDICATION = "mpegh-profile-level-indication";
E const char* AMEDIAFORMAT_KEY_MPEGH_REFERENCE_CHANNEL_LAYOUT = "mpegh-reference-channel-layout";
E const char* AMEDIAFORMAT_KEY_OPERATING_RATE = "operating-rate";
E const char* AMEDIAFORMAT_KEY_PCM_ENCODING = "pcm-encoding";
E const char* AMEDIAFORMAT_KEY_PICTURE_TYPE = "picture-type";
E const char* AMEDIAFORMAT_KEY_PRIORITY = "priority";
E const char* AMEDIAFORMAT_KEY_PROFILE = "profile";
E const char* AMEDIAFORMAT_KEY_PCM_BIG_ENDIAN = "pcm-big-endian";
E const char* AMEDIAFORMAT_KEY_PSSH = "pssh";
E const char* AMEDIAFORMAT_KEY_PUSH_BLANK_BUFFERS_ON_STOP = "push-blank-buffers-on-shutdown";
E const char* AMEDIAFORMAT_KEY_REPEAT_PREVIOUS_FRAME_AFTER = "repeat-previous-frame-after";
E const char* AMEDIAFORMAT_KEY_ROTATION = "rotation-degrees";
E const char* AMEDIAFORMAT_KEY_SAMPLE_FILE_OFFSET = "sample-file-offset";
E const char* AMEDIAFORMAT_KEY_SAMPLE_RATE = "sample-rate";
E const char* AMEDIAFORMAT_KEY_SAMPLE_TIME_BEFORE_APPEND = "sample-time-before-append";
E const char* AMEDIAFORMAT_KEY_SAR_HEIGHT = "sar-height";
E const char* AMEDIAFORMAT_KEY_SAR_WIDTH = "sar-width";
E const char* AMEDIAFORMAT_KEY_SEI = "sei";
E const char* AMEDIAFORMAT_KEY_SLICE_HEIGHT = "slice-height";
E const char* AMEDIAFORMAT_KEY_SLOW_MOTION_MARKERS = "slow-motion-markers";
E const char* AMEDIAFORMAT_KEY_STRIDE = "stride";
E const char* AMEDIAFORMAT_KEY_TARGET_TIME = "target-time";
E const char* AMEDIAFORMAT_KEY_TEMPORAL_LAYER_COUNT = "temporal-layer-count";
E const char* AMEDIAFORMAT_KEY_TEMPORAL_LAYER_ID = "temporal-layer-id";
E const char* AMEDIAFORMAT_KEY_TEMPORAL_LAYERING = "ts-schema";
E const char* AMEDIAFORMAT_KEY_TEXT_FORMAT_DATA = "text-format-data";
E const char* AMEDIAFORMAT_KEY_THUMBNAIL_CSD_AV1C = "thumbnail-csd-av1c";
E const char* AMEDIAFORMAT_KEY_THUMBNAIL_CSD_HEVC = "thumbnail-csd-hevc";
E const char* AMEDIAFORMAT_KEY_THUMBNAIL_HEIGHT = "thumbnail-height";
E const char* AMEDIAFORMAT_KEY_THUMBNAIL_TIME = "thumbnail-time";
E const char* AMEDIAFORMAT_KEY_THUMBNAIL_WIDTH = "thumbnail-width";
E const char* AMEDIAFORMAT_KEY_TILE_HEIGHT = "tile-height";
E const char* AMEDIAFORMAT_KEY_TILE_WIDTH = "tile-width";
E const char* AMEDIAFORMAT_KEY_TIME_US = "timeUs";
E const char* AMEDIAFORMAT_KEY_TITLE = "title";
E const char* AMEDIAFORMAT_KEY_TRACK_ID = "track-id";
E const char* AMEDIAFORMAT_KEY_TRACK_INDEX = "track-index";
E const char* AMEDIAFORMAT_KEY_VALID_SAMPLES = "valid-samples";
E const char* AMEDIAFORMAT_KEY_VIDEO_ENCODING_STATISTICS_LEVEL = "video-encoding-statistics-level";
E const char* AMEDIAFORMAT_KEY_VIDEO_QP_AVERAGE = "video-qp-average";
E const char* AMEDIAFORMAT_VIDEO_QP_B_MAX = "video-qp-b-max";
E const char* AMEDIAFORMAT_VIDEO_QP_B_MIN = "video-qp-b-min";
E const char* AMEDIAFORMAT_VIDEO_QP_I_MAX = "video-qp-i-max";
E const char* AMEDIAFORMAT_VIDEO_QP_I_MIN = "video-qp-i-min";
E const char* AMEDIAFORMAT_VIDEO_QP_MAX = "video-qp-max";
E const char* AMEDIAFORMAT_VIDEO_QP_MIN = "video-qp-min";
E const char* AMEDIAFORMAT_VIDEO_QP_P_MAX = "video-qp-p-max";
E const char* AMEDIAFORMAT_VIDEO_QP_P_MIN = "video-qp-p-min";
E const char* AMEDIAFORMAT_KEY_WIDTH = "width";
E const char* AMEDIAFORMAT_KEY_XMP_OFFSET = "xmp-offset";
E const char* AMEDIAFORMAT_KEY_XMP_SIZE = "xmp-size";
E const char* AMEDIAFORMAT_KEY_YEAR = "year";
E const char* AMEDIACODEC_KEY_OFFSET_TIME = "time-offset-us";
E const char* AMEDIACODEC_KEY_REQUEST_SYNC_FRAME = "request-sync";
E const char* AMEDIACODEC_KEY_SUSPEND = "drop-input-frames";
E const char* AMEDIACODEC_KEY_SUSPEND_TIME = "drop-start-time-us";
E const char* AMEDIACODEC_KEY_VIDEO_BITRATE = "video-bitrate";

// ---- images --------------------------------------------------------------------

typedef struct { int32_t left, top, right, bottom; } AImageCropRect;
typedef struct { int32_t width, height, stride, format; void* bits; uint32_t reserved[6]; } ANativeWindow_Buffer;
typedef struct ANativeWindow ANativeWindow;
extern ANativeWindow* __gonidbg_window(int32_t width, int32_t height, int32_t format, void (*post)(void*, const ANativeWindow_Buffer*), void* data);
extern void ANativeWindow_release(ANativeWindow* w);
typedef struct AImageReader AImageReader;
typedef struct AImage {
    struct AImage* next;
    AImageReader* reader;
    int32_t width, height, format, row, pixel;
    int64_t time;
    int size;
    uint8_t* data;
} AImage;
typedef struct { void* context; void (*call)(void* context, AImageReader* r); } listener;
struct AImageReader {
    int32_t width, height, format, max;
    uint64_t usage;
    ANativeWindow* window;
    pthread_mutex_t lock;
    pthread_cond_t came;
    AImage* waiting;  // posted, the oldest first
    int acquired, unheard;
    bool closed, listening;
    listener l;
    pthread_t thread;
};
static void* tell(void* p) {  // Android also calls from a thread of its own
    AImageReader* r = p;
    pthread_mutex_lock(&r->lock);
    for (;;) {
        while (!r->unheard && !r->closed) pthread_cond_wait(&r->came, &r->lock);
        if (r->closed) break;
        r->unheard--;
        listener l = r->l;
        pthread_mutex_unlock(&r->lock);
        if (l.call) l.call(l.context, r);
        pthread_mutex_lock(&r->lock);
    }
    pthread_mutex_unlock(&r->lock);
    return NULL;
}
static void drop(AImage* i) { free(i->data), free(i); }
static void posted(void* p, const ANativeWindow_Buffer* b) {
    AImageReader* r = p;
    int pixel = b->format == 3 ? 3 : b->format == 4 ? 2 : b->format == 0x16 ? 8 : b->format == 0x38 ? 1 : 4;
    AImage* i = calloc(1, sizeof *i);
    *i = (AImage){NULL, r, b->width, b->height, b->format, b->stride * pixel, pixel, 0, 0, NULL};
    i->size = i->row * (i->height - 1) + i->width * pixel;
    i->data = malloc((size_t)i->row * i->height);
    memcpy(i->data, b->bits, (size_t)i->row * i->height);
    struct timespec t;
    clock_gettime(CLOCK_MONOTONIC, &t);
    i->time = t.tv_sec * 1000000000ll + t.tv_nsec;
    pthread_mutex_lock(&r->lock);
    int n = 1;
    AImage** end = &r->waiting;
    while (*end) end = &(*end)->next, n++;
    *end = i;
    if (n > r->max + 1) {  // Android makes who draws wait; here it would be for ever
        AImage* old = r->waiting;
        r->waiting = old->next;
        drop(old);
    }
    if (r->l.call) r->unheard++, pthread_cond_signal(&r->came);
    pthread_mutex_unlock(&r->lock);
}
static bool image_format(int32_t f, uint64_t usage) {
    switch (f) {
        case 1: case 2: case 3: case 4: case 0x16: case 0x23: case 0x100: case 0x20: case 0x1002: case 0x24: case 0x25: case 0x26: case 0x44363159:
        case 0x101: case 0x20203859: case 0x48454946: case 0x69656963: case 0x1003: case 0x36: return true;
        case 0x22: return !(usage & 6);  // PRIVATE: not for the processor
    }
    return false;
}
E media_status_t AImageReader_newWithUsage(int32_t width, int32_t height, int32_t format, uint64_t usage, int32_t max, AImageReader** out) {
    if (!out || width < 1 || height < 1 || max < 1 || max > 62 || !image_format(format, usage)) return INVALID_PARAMETER;
    AImageReader* r = calloc(1, sizeof *r);
    r->width = width, r->height = height, r->format = format, r->usage = usage, r->max = max;
    pthread_mutex_init(&r->lock, NULL);
    pthread_cond_init(&r->came, NULL);
    r->window = __gonidbg_window(width, height, format, posted, r);
    *out = r;
    return OK;
}
E media_status_t AImageReader_new(int32_t width, int32_t height, int32_t format, int32_t max, AImageReader** out) { return AImageReader_newWithUsage(width, height, format, 3, max, out); }
E media_status_t AImageReader_newWithDataSpace(int32_t w, int32_t h, uint64_t usage, int32_t max, uint32_t format, int32_t space, AImageReader** out) { return (void)space, AImageReader_newWithUsage(w, h, format, usage, max, out); }
E void AImageReader_delete(AImageReader* r) {
    if (!r) return;
    pthread_mutex_lock(&r->lock);
    r->closed = true;
    pthread_cond_signal(&r->came);
    pthread_mutex_unlock(&r->lock);
    if (r->listening) {
        if (pthread_equal(r->thread, pthread_self())) pthread_detach(r->thread);
        else pthread_join(r->thread, NULL);
    }
    while (r->waiting) {
        AImage* i = r->waiting;
        r->waiting = i->next;
        drop(i);
    }
    ANativeWindow_release(r->window);
    if (!r->acquired) free(r);  // or an image still says that it is of it
}
E media_status_t AImageReader_getWindow(AImageReader* r, ANativeWindow** out) { return r && out ? (*out = r->window, OK) : INVALID_PARAMETER; }
E media_status_t AImageReader_getWindowNativeHandle(AImageReader* r, void** out) { return r && out ? UNKNOWN : INVALID_PARAMETER; }
#define OF_READER(name, field) \
    E media_status_t AImageReader_get##name(const AImageReader* r, int32_t* out) { return r && out ? (*out = r->field, OK) : INVALID_PARAMETER; }
OF_READER(Width, width)
OF_READER(Height, height)
OF_READER(Format, format)
OF_READER(MaxImages, max)
E media_status_t AImageReader_setImageListener(AImageReader* r, listener* l) {
    if (!r) return INVALID_PARAMETER;
    pthread_mutex_lock(&r->lock);
    r->l = l ? *l : (listener){NULL, NULL};
    if (l && !r->listening) r->listening = !pthread_create(&r->thread, NULL, tell, r);
    pthread_mutex_unlock(&r->lock);
    return OK;
}
E media_status_t AImageReader_setBufferRemovedListener(AImageReader* r, void* l) { return (void)l, r ? OK : INVALID_PARAMETER; }
static media_status_t acquire(AImageReader* r, AImage** out, int* fence, bool latest) {
    if (!r || !out) return INVALID_PARAMETER;
    media_status_t status = OK;
    *out = NULL;
    if (fence) *fence = -1;
    pthread_mutex_lock(&r->lock);
    if (r->acquired >= r->max) status = MAX_IMAGES;
    else if (!r->waiting) status = NO_BUFFER;
    else {
        while (latest && r->waiting->next && r->acquired + 1 < r->max) {
            AImage* old = r->waiting;
            r->waiting = old->next;
            drop(old);
        }
        *out = r->waiting;
        r->waiting = (*out)->next;
        r->acquired++;
    }
    pthread_mutex_unlock(&r->lock);
    return status;
}
E media_status_t AImageReader_acquireNextImage(AImageReader* r, AImage** out) { return acquire(r, out, NULL, false); }
E media_status_t AImageReader_acquireLatestImage(AImageReader* r, AImage** out) { return acquire(r, out, NULL, true); }
E media_status_t AImageReader_acquireNextImageAsync(AImageReader* r, AImage** out, int* fence) { return acquire(r, out, fence, false); }
E media_status_t AImageReader_acquireLatestImageAsync(AImageReader* r, AImage** out, int* fence) { return acquire(r, out, fence, true); }

E void AImage_delete(AImage* i) {
    if (!i) return;
    AImageReader* r = i->reader;
    pthread_mutex_lock(&r->lock);
    bool last = !--r->acquired && r->closed;
    pthread_mutex_unlock(&r->lock);
    if (last) free(r);
    drop(i);
}
extern int close(int fd);
E void AImage_deleteAsync(AImage* i, int fence) {
    AImage_delete(i);
    if (i && fence >= 0) close(fence);
}
#define OF_IMAGE(name, type, value) \
    E media_status_t AImage_get##name(const AImage* i, type* out) { return i && out ? (*out = value, OK) : INVALID_PARAMETER; }
OF_IMAGE(Width, int32_t, i->width)
OF_IMAGE(Height, int32_t, i->height)
OF_IMAGE(Format, int32_t, i->format)
OF_IMAGE(Timestamp, int64_t, i->time)
OF_IMAGE(NumberOfPlanes, int32_t, 1)
OF_IMAGE(DataSpace, int32_t, 0)
OF_IMAGE(CropRect, AImageCropRect, ((AImageCropRect){0, 0, i->width, i->height}))
E media_status_t AImage_getPlanePixelStride(const AImage* i, int plane, int32_t* out) { return i && out && !plane ? (*out = i->pixel, OK) : INVALID_PARAMETER; }
E media_status_t AImage_getPlaneRowStride(const AImage* i, int plane, int32_t* out) { return i && out && !plane ? (*out = i->row, OK) : INVALID_PARAMETER; }
E media_status_t AImage_getPlaneData(const AImage* i, int plane, uint8_t** data, int* size) { return i && data && size && !plane ? (*data = i->data, *size = i->size, OK) : INVALID_PARAMETER; }
E media_status_t AImage_getHardwareBuffer(const AImage* i, void** out) { return i && out ? UNKNOWN : INVALID_PARAMETER; }

// ---- DRM -----------------------------------------------------------------------
//
// The device has the schemes and the properties that the host says, and no licences.

bool __gonidbg_drm(const uint8_t uuid[16]);  // in Go
// The size of a property, which goes to out if it has that much; -1 if there is none.
int32_t __gonidbg_drm_property(const uint8_t uuid[16], const char* name, int32_t bytes, void* out, int32_t max);
int32_t __gonidbg_drm_session(void* out, int32_t max);  // a new one's name

typedef struct { const uint8_t* ptr; size_t length; } bytes_t;
typedef struct { const char *key, *value; } pair;
struct session { struct session* next; size_t length; uint8_t id[]; };
struct property { struct property* next; bool bytes; size_t size; char* value; char name[]; };
typedef struct AMediaDrm {
    bool there;
    uint8_t uuid[16];
    struct session* sessions;
    struct property* set;  // by the program
    void* given[2];                             // the last text and the last bytes
} AMediaDrm;

E bool AMediaDrm_isCryptoSchemeSupported(const uint8_t* uuid, const char* mime) { return (void)mime, __gonidbg_drm(uuid); }
E AMediaDrm* AMediaDrm_createByUUID(const uint8_t* uuid) {  // there is one even for a scheme that there is not
    AMediaDrm* m = calloc(1, sizeof *m);
    m->there = __gonidbg_drm(uuid);
    memcpy(m->uuid, uuid, 16);
    return m;
}
E void AMediaDrm_release(AMediaDrm* m) {
    for (struct session *s = m->sessions, *n; s; s = n) n = s->next, free(s);
    for (struct property *p = m->set, *n; p; p = n) n = p->next, free(p->value), free(p);
    free(m->given[0]), free(m->given[1]), free(m);
}
#define THERE \
    if (!m || !m->there) return INVALID_OBJECT
static struct session** session(AMediaDrm* m, const bytes_t* id) {
    struct session** s = &m->sessions;
    while (*s && ((*s)->length != id->length || memcmp((*s)->id, id->ptr, id->length))) s = &(*s)->next;
    return s;
}
#define OPEN(id)                          \
    THERE;                                \
    if (!(id)) return INVALID_PARAMETER;  \
    if (!*session(m, id)) return SESSION_NOT_OPENED
E media_status_t AMediaDrm_openSession(AMediaDrm* m, bytes_t* out) {
    THERE;
    if (!out) return INVALID_PARAMETER;
    struct session* s = calloc(1, sizeof *s + 64);
    s->length = __gonidbg_drm_session(s->id, 64);
    s->next = m->sessions, m->sessions = s;
    *out = (bytes_t){s->id, s->length};
    return OK;
}
E media_status_t AMediaDrm_closeSession(AMediaDrm* m, const bytes_t* id) {
    OPEN(id);
    struct session **s = session(m, id), *gone = *s;
    *s = gone->next;
    free(gone);
    return OK;
}
static media_status_t property(AMediaDrm* m, const char* name, bool bytes, size_t* size) {
    char* v = NULL;
    for (struct property* p = m->set; p && !v; p = p->next)
        if (p->bytes == bytes && !strcmp(p->name, name)) {
            v = malloc(p->size + 1);
            memcpy(v, p->value, *size = p->size);
        }
    if (!v) {
        int32_t n = __gonidbg_drm_property(m->uuid, name, bytes, NULL, 0);
        if (n < 0) return bytes ? UNKNOWN : INVALID_PARAMETER;  // as ClearKey's
        v = malloc(n + 1);
        *size = __gonidbg_drm_property(m->uuid, name, bytes, v, n);
    }
    v[*size] = 0;
    free(m->given[bytes]);
    m->given[bytes] = v;
    return OK;
}
E media_status_t AMediaDrm_getPropertyString(AMediaDrm* m, const char* name, const char** out) {
    THERE;
    if (!name || !out) return INVALID_PARAMETER;
    size_t size;
    media_status_t s = property(m, name, false, &size);
    *out = s ? NULL : m->given[0];
    return s;
}
E media_status_t AMediaDrm_getPropertyByteArray(AMediaDrm* m, const char* name, bytes_t* out) {
    THERE;
    if (!name || !out) return INVALID_PARAMETER;
    size_t size = 0;
    media_status_t s = property(m, name, true, &size);
    *out = s ? (bytes_t){NULL, 0} : (bytes_t){m->given[1], size};
    return s;
}
static media_status_t set(AMediaDrm* m, const char* name, bool bytes, const void* value, size_t size) {
    if (__gonidbg_drm_property(m->uuid, name, bytes, NULL, 0) < 0) return UNKNOWN;
    struct property* p = calloc(1, sizeof *p + strlen(name) + 1);
    strcpy(p->name, name);
    p->bytes = bytes, p->size = size, p->value = malloc(size + 1);
    memcpy(p->value, value, size);
    p->next = m->set, m->set = p;
    return OK;
}
E media_status_t AMediaDrm_setPropertyString(AMediaDrm* m, const char* name, const char* v) { THERE; return set(m, name, false, v, strlen(v)); }
E media_status_t AMediaDrm_setPropertyByteArray(AMediaDrm* m, const char* name, const uint8_t* v, size_t n) { THERE; return set(m, name, true, v, n); }
E media_status_t AMediaDrm_setOnEventListener(AMediaDrm* m, void* l) { THERE; return (void)l, OK; }
E media_status_t AMediaDrm_setOnExpirationUpdateListener(AMediaDrm* m, void* l) { THERE; return (void)l, OK; }
E media_status_t AMediaDrm_setOnKeysChangeListener(AMediaDrm* m, void* l) { THERE; return (void)l, OK; }
E media_status_t AMediaDrm_getKeyRequestWithDefaultUrlAndType(AMediaDrm* m, const bytes_t* scope, const uint8_t* init, size_t n, const char* mime, int32_t type, const pair* more, size_t nmore, const uint8_t** out, size_t* size, const char** url, int32_t* kind) {
    (void)init, (void)n, (void)more, (void)nmore, (void)url, (void)kind;
    THERE;
    if (!mime || !scope || !out || !size) return INVALID_PARAMETER;
    OPEN(scope);
    return type < 1 || type > 3 ? INVALID_PARAMETER : NOT_PROVISIONED;
}
E media_status_t AMediaDrm_getKeyRequest(AMediaDrm* m, const bytes_t* scope, const uint8_t* init, size_t n, const char* mime, int32_t type, const pair* more, size_t nmore, const uint8_t** out, size_t* size) {
    return AMediaDrm_getKeyRequestWithDefaultUrlAndType(m, scope, init, n, mime, type, more, nmore, out, size, NULL, NULL);
}
E media_status_t AMediaDrm_provideKeyResponse(AMediaDrm* m, const bytes_t* scope, const uint8_t* r, size_t n, bytes_t* set) {
    THERE;
    if (!r || !n || !set) return INVALID_PARAMETER;
    OPEN(scope);
    *set = (bytes_t){NULL, 0};
    return NOT_PROVISIONED;
}
E media_status_t AMediaDrm_restoreKeys(AMediaDrm* m, const bytes_t* id, const bytes_t* set) {
    THERE;
    if (!set) return INVALID_PARAMETER;
    OPEN(id);
    return UNKNOWN;
}
E media_status_t AMediaDrm_removeKeys(AMediaDrm* m, const bytes_t* set) { THERE; return set ? UNKNOWN : INVALID_PARAMETER; }
E media_status_t AMediaDrm_queryKeyStatus(AMediaDrm* m, const bytes_t* id, pair* out, size_t* n) {
    (void)out;
    THERE;
    if (!n) return INVALID_PARAMETER;
    OPEN(id);
    *n = 0;
    return OK;
}
E media_status_t AMediaDrm_getProvisionRequest(AMediaDrm* m, const uint8_t** out, size_t* n, const char** url) { THERE; return (void)out, (void)n, (void)url, INVALID_PARAMETER; }
E media_status_t AMediaDrm_provideProvisionResponse(AMediaDrm* m, const uint8_t* r, size_t n) { THERE; return !r || !n ? INVALID_PARAMETER : UNKNOWN; }
E media_status_t AMediaDrm_getSecureStops(AMediaDrm* m, bytes_t* out, size_t* n) { THERE; return (void)out, n ? (*n = 0, OK) : INVALID_PARAMETER; }
E media_status_t AMediaDrm_releaseSecureStops(AMediaDrm* m, const bytes_t* r) { THERE; return r ? OK : INVALID_PARAMETER; }
// Without keys nothing is ciphered or signed.
E media_status_t AMediaDrm_encrypt(AMediaDrm* m, const bytes_t* id) { OPEN(id); return UNKNOWN; }
E media_status_t AMediaDrm_decrypt(AMediaDrm* m, const bytes_t* id) { OPEN(id); return UNKNOWN; }
E media_status_t AMediaDrm_sign(AMediaDrm* m, const bytes_t* id) { OPEN(id); return UNKNOWN; }
E media_status_t AMediaDrm_verify(AMediaDrm* m, const bytes_t* id) { OPEN(id); return UNKNOWN; }

E bool AMediaCrypto_isCryptoSchemeSupported(const uint8_t* uuid) { return __gonidbg_drm(uuid); }
E bool AMediaCrypto_requiresSecureDecoderComponent(const char* mime) { return (void)mime, false; }
E void* AMediaCrypto_new(const uint8_t* uuid, const void* data, size_t n) { return (void)data, (void)n, __gonidbg_drm(uuid) ? calloc(1, 1) : NULL; }
E void AMediaCrypto_delete(void* c) { free(c); }

// ---- codecs and files ------------------------------------------------------------

typedef struct { int n, mode; uint32_t crypt, skip; size_t *clear, *encrypted; uint8_t key[16], iv[16]; } AMediaCodecCryptoInfo;
E AMediaCodecCryptoInfo* AMediaCodecCryptoInfo_new(int n, const uint8_t* key, const uint8_t* iv, int mode, const size_t* clear, const size_t* encrypted) {
    AMediaCodecCryptoInfo* c = calloc(1, sizeof *c);
    c->n = n, c->mode = mode, c->clear = calloc(n, sizeof(size_t)), c->encrypted = calloc(n, sizeof(size_t));
    memcpy(c->key, key, 16), memcpy(c->iv, iv, 16), memcpy(c->clear, clear, n * sizeof(size_t)), memcpy(c->encrypted, encrypted, n * sizeof(size_t));
    return c;
}
E void AMediaCodecCryptoInfo_setPattern(AMediaCodecCryptoInfo* c, const uint32_t* pattern) { c->crypt = pattern[0], c->skip = pattern[1]; }
E media_status_t AMediaCodecCryptoInfo_delete(AMediaCodecCryptoInfo* c) { return c ? (free(c->clear), free(c->encrypted), free(c), OK) : OK; }
E size_t AMediaCodecCryptoInfo_getNumSubSamples(AMediaCodecCryptoInfo* c) { return c->n; }
E int AMediaCodecCryptoInfo_getMode(AMediaCodecCryptoInfo* c) { return c ? c->mode : INVALID_OBJECT; }
#define OF_CRYPTO(name, field, size) \
    E media_status_t AMediaCodecCryptoInfo_get##name(AMediaCodecCryptoInfo* c, void* out) { return !c ? INVALID_OBJECT : !out ? INVALID_PARAMETER : (memcpy(out, c->field, size), OK); }
OF_CRYPTO(Key, key, 16)
OF_CRYPTO(IV, iv, 16)
OF_CRYPTO(ClearBytes, clear, c->n * sizeof(size_t))
OF_CRYPTO(EncryptedBytes, encrypted, c->n * sizeof(size_t))
E bool AMediaCodecActionCode_isRecoverable(int32_t code) { return code == 2; }
E bool AMediaCodecActionCode_isTransient(int32_t code) { return code == 1; }

// Nobody has a codec to call these with.
#define NONE(name) \
    E void* name(void) { return NULL; }
#define FAILS(name, status) \
    E long name(void) { return status; }
#define NOTHING(name) \
    E void name(void) {}
NONE(AMediaCodec_createCodecByName)
NONE(AMediaCodec_createDecoderByType)
NONE(AMediaCodec_createEncoderByType)
NONE(AMediaCodec_createCodecByNameForClient)
NONE(AMediaCodec_createDecoderByTypeForClient)
NONE(AMediaCodec_createEncoderByTypeForClient)
NONE(AMediaCodec_getInputBuffer)
NONE(AMediaCodec_getOutputBuffer)
NONE(AMediaCodec_getOutputFormat)
NONE(AMediaCodec_getInputFormat)
NONE(AMediaCodec_getBufferFormat)
NONE(AMediaMuxer_new)
NONE(AMediaMuxer_getTrackFormat)
FAILS(AMediaCodec_delete, INVALID_OBJECT)
FAILS(AMediaCodec_configure, INVALID_OBJECT)
FAILS(AMediaCodec_start, INVALID_OBJECT)
FAILS(AMediaCodec_stop, INVALID_OBJECT)
FAILS(AMediaCodec_flush, INVALID_OBJECT)
FAILS(AMediaCodec_queueInputBuffer, INVALID_OBJECT)
FAILS(AMediaCodec_queueSecureInputBuffer, INVALID_OBJECT)
FAILS(AMediaCodec_dequeueInputBuffer, INVALID_OBJECT)
FAILS(AMediaCodec_dequeueOutputBuffer, INVALID_OBJECT)
FAILS(AMediaCodec_getName, INVALID_OBJECT)
FAILS(AMediaCodec_releaseOutputBuffer, INVALID_OBJECT)
FAILS(AMediaCodec_releaseOutputBufferAtTime, INVALID_OBJECT)
FAILS(AMediaCodec_setOutputSurface, INVALID_OBJECT)
FAILS(AMediaCodec_setParameters, INVALID_OBJECT)
FAILS(AMediaCodec_createInputSurface, INVALID_OBJECT)
FAILS(AMediaCodec_createPersistentInputSurface, INVALID_OBJECT)
FAILS(AMediaCodec_setInputSurface, INVALID_OBJECT)
FAILS(AMediaCodec_signalEndOfInputStream, INVALID_OBJECT)
FAILS(AMediaCodec_setAsyncNotifyCallback, INVALID_OBJECT)
FAILS(AMediaCodec_setOnFrameRenderedCallback, INVALID_OBJECT)
FAILS(AMediaCodec_releaseCrypto, INVALID_OBJECT)
FAILS(AMediaMuxer_delete, INVALID_OBJECT)
FAILS(AMediaMuxer_setLocation, INVALID_OBJECT)
FAILS(AMediaMuxer_setOrientationHint, INVALID_OBJECT)
FAILS(AMediaMuxer_addTrack, INVALID_OBJECT)
FAILS(AMediaMuxer_start, INVALID_OBJECT)
FAILS(AMediaMuxer_stop, INVALID_OBJECT)
FAILS(AMediaMuxer_writeSampleData, INVALID_OBJECT)
FAILS(AMediaMuxer_append, INVALID_OBJECT)
FAILS(AMediaMuxer_getTrackCount, INVALID_OBJECT)
NOTHING(AMediaCodec_releaseName)

typedef struct { void *user, *read, *size, *close, *available; } AMediaDataSource;
E AMediaDataSource* AMediaDataSource_new(void) { return calloc(1, sizeof(AMediaDataSource)); }
E AMediaDataSource* AMediaDataSource_newUri(const char* uri, int n, const char* const* headers) { return (void)uri, (void)n, (void)headers, NULL; }
E void AMediaDataSource_close(AMediaDataSource* s) { if (s->close) ((void (*)(void*))s->close)(s->user); }
E void AMediaDataSource_delete(AMediaDataSource* s) { free(s); }
E void AMediaDataSource_setUserdata(AMediaDataSource* s, void* v) { s->user = v; }
E void AMediaDataSource_setReadAt(AMediaDataSource* s, void* v) { s->read = v; }
E void AMediaDataSource_setGetSize(AMediaDataSource* s, void* v) { s->size = v; }
E void AMediaDataSource_setClose(AMediaDataSource* s, void* v) { s->close = v; }
E void AMediaDataSource_setGetAvailableSize(AMediaDataSource* s, void* v) { s->available = v; }

E void* AMediaExtractor_new(void) { return calloc(1, 1); }
E media_status_t AMediaExtractor_delete(void* e) { return free(e), OK; }
E AMediaFormat* AMediaExtractor_getFileFormat(void* e) { return (void)e, AMediaFormat_new(); }
E AMediaFormat* AMediaExtractor_getTrackFormat(void* e, size_t i) { return (void)e, (void)i, AMediaFormat_new(); }
E size_t AMediaExtractor_getTrackCount(void* e) { return (void)e, 0; }
E bool AMediaExtractor_advance(void* e) { return (void)e, false; }
E int64_t AMediaExtractor_getSampleTime(void* e) { return (void)e, -1; }
E int64_t AMediaExtractor_getCachedDuration(void* e) { return (void)e, -1; }
E uint32_t AMediaExtractor_getSampleFlags(void* e) { return (void)e, -1; }
NONE(AMediaExtractor_getPsshInfo)
NONE(AMediaExtractor_getSampleCryptoInfo)
FAILS(AMediaExtractor_setDataSource, UNSUPPORTED)
FAILS(AMediaExtractor_setDataSourceFd, UNSUPPORTED)
FAILS(AMediaExtractor_setDataSourceCustom, UNSUPPORTED)
FAILS(AMediaExtractor_selectTrack, UNKNOWN)
FAILS(AMediaExtractor_unselectTrack, UNKNOWN)
FAILS(AMediaExtractor_seekTo, UNKNOWN)
FAILS(AMediaExtractor_getSampleFormat, UNKNOWN)
FAILS(AMediaExtractor_readSampleData, -1)
FAILS(AMediaExtractor_getSampleSize, -1)
FAILS(AMediaExtractor_getSampleTrackIndex, -1)
