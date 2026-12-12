# SPDX-FileCopyrightText: 2026 Kent Lin, Luis Quillas, Jeniffer Castillo
# SPDX-License-Identifier: Apache-2.0
import hashlib
import io
import os
from contextlib import asynccontextmanager
from threading import Lock

import numpy as np
import torch
from fastapi import FastAPI, HTTPException, Response
from pocket_tts import TTSModel, export_model_state
from pydantic import BaseModel, Field
from scipy.io import wavfile

inference = Lock()


@asynccontextmanager
async def lifespan(app):
    torch.set_num_threads(int(os.environ.get('TTS_THREADS', '2')))
    model = TTSModel.load_model(language="spanish")
    app.state.model = model
    # Voz propia: un WAV corto (10-15 s) montado en TTS_VOICE_FILE. Si no existe, voz Lola.
    voice_file = os.environ.get('TTS_VOICE_FILE', '')
    voice = None
    if voice_file and os.path.isfile(voice_file):
        # La voz clonada se exporta una vez a .safetensors (en el volumen de modelos) y los
        # siguientes arranques la cargan al instante. La clave es el contenido del WAV.
        with open(voice_file, 'rb') as source:
            digest = hashlib.sha256(source.read()).hexdigest()[:16]
        cached = os.path.join(os.environ.get('HF_HOME', '/models'), f'voz-{digest}.safetensors')
        try:
            if os.path.isfile(cached):
                voice = model.get_state_for_audio_prompt(cached)
            else:
                voice = model.get_state_for_audio_prompt(voice_file, truncate=True)
                try:
                    export_model_state(voice, cached)
                except OSError as error:
                    print(f'No se pudo guardar la voz exportada: {error}', flush=True)
        except ValueError as error:
            # Los pesos publicos sin clonacion solo admiten las voces del catalogo.
            print(f'No se pudo clonar {voice_file}: {error}', flush=True)
    app.state.voice = voice if voice is not None else model.get_state_for_audio_prompt("lola")
    yield


app = FastAPI(lifespan=lifespan, docs_url=None, redoc_url=None, openapi_url=None)


class Speech(BaseModel):
    text: str = Field(min_length=1, max_length=3000)


@app.get("/healthz")
def health():
    return {"status": "ok"}


@app.post("/speech")
def speech(payload: Speech):
    text = payload.text.strip()
    if not text:
        raise HTTPException(400, "Se requiere texto")
    # Las frases llegan en paralelo: se encolan en vez de rechazarlas.
    if not inference.acquire(timeout=120):
        raise HTTPException(503, "La voz está ocupada")
    try:
        model = app.state.model
        samples = model.generate_audio(app.state.voice, text).cpu().numpy()
    finally:
        inference.release()
    audio = io.BytesIO()
    wavfile.write(audio, model.sample_rate, (np.clip(samples, -1, 1) * 32767).astype(np.int16))
    return Response(audio.getvalue(), media_type="audio/wav")
