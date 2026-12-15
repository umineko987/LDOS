"""Derive the compact centered-logit projection of the pinned Kaloscope 2.0 model."""
from __future__ import annotations

import os
import secrets
import stat
import zipfile
from pathlib import Path

import numpy as np

BN = b"/head/bn/BatchNormalization_output_0"
DIM = 1024


def _varint(data: bytes, pos: int) -> tuple[int, int]:
    value = 0
    for shift in range(0, 64, 7):
        byte = data[pos]
        pos += 1
        value |= (byte & 127) << shift
        if byte < 128:
            return value, pos
    raise ValueError("invalid ONNX integer")


def _encode(value: int) -> bytes:
    result = bytearray()
    while value >= 128:
        result.append((value & 127) | 128)
        value >>= 7
    result.append(value)
    return bytes(result)


def _messages(data: bytes, start: int, end: int):
    """Length-delimited protobuf fields only. Called after checking the exact model SHA."""
    pos = start
    while pos < end:
        tag_pos = pos
        tag, pos = _varint(data, pos)
        wire = tag & 7
        if wire == 2:
            length, pos = _varint(data, pos)
            yield tag >> 3, pos, pos + length, tag_pos
            pos += length
        elif wire == 0:
            _, pos = _varint(data, pos)
        elif wire in (1, 5):
            pos += 8 if wire == 1 else 4
        else:
            raise ValueError("unexpected ONNX wire type")


def _derive(weights: np.ndarray, bias: np.ndarray) -> tuple[np.ndarray, np.ndarray]:
    # Wc = U S Vᵀ. Avoid materializing U and its large class-by-rank buffer.
    centered = weights.astype(np.float64)
    centered -= centered.mean(axis=0)
    values, basis = np.linalg.eigh(centered.T @ centered)
    basis = basis[:, :-DIM - 1:-1]
    singular = np.sqrt(values[:-DIM - 1:-1])
    offset = ((bias - bias.mean(dtype=np.float64)) @ centered @ basis) / singular
    return (basis * singular).astype(np.float32), offset.astype(np.float32)


def _projection(folder: Path, metadata: dict, weights: np.ndarray, bias: np.ndarray):
    filename = 'kaloscope_2-0.svd1024.npz'
    directory = os.open(folder, os.O_DIRECTORY | os.O_NOFOLLOW | os.O_RDONLY)
    try:
        try:
            fd = os.open(filename, os.O_NOFOLLOW | os.O_RDONLY | os.O_NONBLOCK, dir_fd=directory)
            with os.fdopen(fd, 'rb') as handle:
                if not stat.S_ISREG(os.fstat(fd).st_mode):
                    raise RuntimeError('投影缓存必须是普通文件')
                if not zipfile.is_zipfile(handle):
                    raise ValueError("invalid projection archive")
                handle.seek(0)
                with np.load(handle, allow_pickle=False) as cached:
                    if all(cached[k].item() == v for k, v in metadata.items()):
                        matrix, offset = cached['matrix'], cached['offset']
                        if (matrix.shape == (weights.shape[1], DIM) and offset.shape == (DIM,)
                                and matrix.dtype == offset.dtype == np.float32
                                and np.isfinite(matrix).all() and np.isfinite(offset).all()):
                            return matrix, offset
        except (FileNotFoundError, KeyError, ValueError, EOFError, zipfile.BadZipFile):
            pass  # Missing or corrupt derived data can be regenerated from the verified model.
        matrix, offset = _derive(weights, bias)
        tmp = f'.{filename}.{secrets.token_hex(12)}'
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600, dir_fd=directory)
        try:
            with os.fdopen(fd, 'wb') as out:
                np.savez(out, matrix=matrix, offset=offset, **metadata)
                out.flush()
                os.fsync(out.fileno())
            os.replace(tmp, filename, src_dir_fd=directory, dst_dir_fd=directory)
        except BaseException:
            os.unlink(tmp, dir_fd=directory)
            raise
        return matrix, offset
    finally:
        os.close(directory)


def prepare(data: bytes, folder: Path, sha: str, repr_id: str, input_size: int):
    """Expose head.bn only in memory. The original ONNX remains byte-for-byte unchanged."""
    graph = next((field for field in _messages(data, 0, len(data)) if field[0] == 7), None)
    if graph is None or BN not in data:
        return data, None
    _, start, end, tag_pos = graph
    tensors = {}
    for field, left, right, _ in _messages(data, start, end):
        if field != 5:  # GraphProto.initializer
            continue
        fields = {key: (a, b) for key, a, b, _ in _messages(data, left, right)}
        name = data[slice(*fields[8])]
        if name in (b'head.l.weight', b'head.l.bias'):
            a, b = fields[9]  # TensorProto.raw_data
            tensors[name] = np.frombuffer(data, dtype='<f4', count=(b - a) // 4, offset=a)
    if len(tensors) != 2:
        return data, None
    metadata = dict(model_sha256=sha, repr_id=repr_id, input_size=input_size, dim=DIM, quant='int8_per_vec')
    bias = tensors[b'head.l.bias']
    projection = _projection(folder, metadata, tensors[b'head.l.weight'].reshape(len(bias), -1), bias)
    # GraphProto.output = ValueInfoProto(name, tensor(float)).
    info = b'\x0a' + _encode(len(BN)) + BN + b'\x12\x04\x0a\x02\x08\x01'
    extra = b'\x62' + _encode(len(info)) + info
    patched = b''.join((data[:tag_pos], b'\x3a', _encode(end - start + len(extra)),
                        memoryview(data)[start:end], extra, data[end:]))
    return patched, projection
