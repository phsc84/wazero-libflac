/*
 * flac_shim: the interface DeskSafe calls in libflac.wasm (ABI 1).
 *
 * The module decodes one FLAC stream at a time, pulled block by block. It
 * has no file system: it reads the stream through one imported function,
 *
 *   env.ds_read(buf, len) -> n   n > 0 bytes read, 0 at the end, -1 to abort
 *
 * which the host implements (DeskSafe passes "fLaC", STREAMINFO and the
 * audio frames). Use:
 *
 *   ds_open()          0, or < 0 when the stream can't be opened
 *   ds_info()          pointer to a ds_info, valid after ds_open
 *   ds_decode()        frames in the next block (interleaved float32 in
 *                      [-1, 1) at ds_buffer()), 0 at the end, < 0 on error
 *   ds_close()         DS_MD5_OK, DS_MD5_MISMATCH or DS_MD5_NONE; frees
 *                      everything, so ds_open can start the next stream
 *   ds_errors()        frames libFLAC reported as damaged (lost sync, bad
 *                      header, CRC mismatch); decoding goes on after them
 *   ds_error()         a short message after a failure
 *
 * The same shape is used by wazero-mpg123 (SPEC-audio RG-9 in DeskSafe).
 */
#ifndef FLAC_SHIM_H
#define FLAC_SHIM_H

#include <stdint.h>

#define DS_ABI_VERSION 1

#define DS_MD5_OK 0
#define DS_MD5_MISMATCH 1
#define DS_MD5_NONE 2 /* STREAMINFO has no MD5 (all zeros) */

/* 24 bytes, little endian, no padding. */
typedef struct {
  int32_t sample_rate;
  int32_t channels;
  int32_t bits_per_sample;
  int32_t md5_present;
  int64_t total_samples; /* per channel; 0 when unknown */
} ds_info;

#endif
