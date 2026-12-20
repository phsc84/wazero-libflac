/* flac_shim: see flac_shim.h. */
#include "flac_shim.h"

#include <string.h>

#include "FLAC/stream_decoder.h"

#define EXPORT(name) __attribute__((export_name(name)))

__attribute__((import_module("env"), import_name("ds_read")))
extern int32_t ds_read(void *buf, int32_t len);

/* One FLAC block holds at most 65535 samples of at most 8 channels. */
static float buffer[65535 * 8];
static int32_t frames;
static ds_info info;
static int32_t errors;
static const char *message = "";
static FLAC__StreamDecoder *dec;
static FLAC__bool aborted;

static FLAC__StreamDecoderReadStatus on_read(const FLAC__StreamDecoder *d, FLAC__byte data[], size_t *bytes, void *client) {
  (void)d; (void)client;
  int32_t want = *bytes > 0x7fffffff ? 0x7fffffff : (int32_t)*bytes;
  int32_t n = ds_read(data, want);
  if (n < 0) {
    aborted = true;
    *bytes = 0;
    return FLAC__STREAM_DECODER_READ_STATUS_ABORT;
  }
  *bytes = (size_t)n;
  return n == 0 ? FLAC__STREAM_DECODER_READ_STATUS_END_OF_STREAM : FLAC__STREAM_DECODER_READ_STATUS_CONTINUE;
}

static FLAC__StreamDecoderWriteStatus on_write(const FLAC__StreamDecoder *d, const FLAC__Frame *frame,
                                               const FLAC__int32 *const in[], void *client) {
  (void)d; (void)client;
  uint32_t n = frame->header.blocksize, ch = frame->header.channels;
  uint32_t bps = frame->header.bits_per_sample;
  if (ch == 0 || ch > 8 || bps == 0 || bps > 32 || n > 65535) {
    message = "unsupported block";
    return FLAC__STREAM_DECODER_WRITE_STATUS_ABORT;
  }
  const double scale = 1.0 / (double)((int64_t)1 << (bps - 1));
  for (uint32_t c = 0; c < ch; c++) {
    const FLAC__int32 *src = in[c];
    for (uint32_t i = 0; i < n; i++) buffer[i * ch + c] = (float)(src[i] * scale);
  }
  frames = (int32_t)n;
  return FLAC__STREAM_DECODER_WRITE_STATUS_CONTINUE;
}

static void on_metadata(const FLAC__StreamDecoder *d, const FLAC__StreamMetadata *m, void *client) {
  (void)d; (void)client;
  if (m->type != FLAC__METADATA_TYPE_STREAMINFO) return;
  const FLAC__StreamMetadata_StreamInfo *si = &m->data.stream_info;
  info.sample_rate = (int32_t)si->sample_rate;
  info.channels = (int32_t)si->channels;
  info.bits_per_sample = (int32_t)si->bits_per_sample;
  info.total_samples = (int64_t)si->total_samples;
  info.md5_present = 0;
  for (int i = 0; i < 16; i++) if (si->md5sum[i]) info.md5_present = 1;
}

static void on_error(const FLAC__StreamDecoder *d, FLAC__StreamDecoderErrorStatus status, void *client) {
  (void)d; (void)status; (void)client;
  errors++;
}

static void release(void) {
  if (dec) FLAC__stream_decoder_delete(dec);
  dec = NULL;
}

EXPORT("ds_abi_version") int32_t ds_abi_version(void) { return DS_ABI_VERSION; }
EXPORT("ds_info") ds_info *ds_info_ptr(void) { return &info; }
EXPORT("ds_buffer") float *ds_buffer(void) { return buffer; }
EXPORT("ds_errors") int32_t ds_errors(void) { return errors; }
EXPORT("ds_error") const char *ds_error(void) { return message; }

EXPORT("ds_open") int32_t ds_open(void) {
  release();
  memset(&info, 0, sizeof info);
  errors = 0;
  frames = 0;
  aborted = false;
  message = "";
  dec = FLAC__stream_decoder_new();
  if (!dec) { message = "out of memory"; return -1; }
  FLAC__stream_decoder_set_md5_checking(dec, true);
  if (FLAC__stream_decoder_init_stream(dec, on_read, NULL, NULL, NULL, NULL, on_write, on_metadata, on_error, NULL) !=
      FLAC__STREAM_DECODER_INIT_STATUS_OK) {
    message = "decoder init failed";
    release();
    return -2;
  }
  if (!FLAC__stream_decoder_process_until_end_of_metadata(dec) || info.channels == 0) {
    message = aborted ? "aborted" : "not a FLAC stream";
    release();
    return -3;
  }
  return 0;
}

EXPORT("ds_decode") int32_t ds_decode(void) {
  if (!dec) { message = "not open"; return -1; }
  for (;;) {
    if (FLAC__stream_decoder_get_state(dec) == FLAC__STREAM_DECODER_END_OF_STREAM) return 0;
    frames = 0;
    if (!FLAC__stream_decoder_process_single(dec)) {
      if (!*message) message = aborted ? "aborted" : FLAC__StreamDecoderStateString[FLAC__stream_decoder_get_state(dec)];
      return -1;
    }
    if (frames > 0) return frames;
  }
}

EXPORT("ds_close") int32_t ds_close(void) {
  if (!dec) return DS_MD5_NONE;
  FLAC__bool ok = FLAC__stream_decoder_finish(dec);
  release();
  if (!info.md5_present) return DS_MD5_NONE;
  return ok ? DS_MD5_OK : DS_MD5_MISMATCH;
}
