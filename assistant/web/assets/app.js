// SPDX-FileCopyrightText: 2026 Kent Lin, Luis Quillas, Jeniffer Castillo
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
const form = document.querySelector("#composer");

if (form) {
  const chat = document.querySelector("#chat");
  const question = document.querySelector("#question");
  const send = document.querySelector("#send");
  const status = document.querySelector("#status");
  const autoplay = document.querySelector("#autoplay");
  const endpoint = "/airi/api/" + encodeURIComponent(document.body.dataset.tenant);
  let history = [];

  async function post(path, body) {
    const response = await fetch(endpoint + path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    if (!response.ok) {
      const error = await response.json().catch(() => ({}));
      throw new Error(error.error || "El asistente no pudo completar la solicitud.");
    }
    return response;
  }

  function addMessage(role, text) {
    const message = document.createElement("article");
    message.className = "message " + role;
    const name = document.createElement("strong");
    name.textContent = role === "user" ? "Tú" : "Asistente IA";
    const body = document.createElement("p");
    body.textContent = text;
    message.append(name, body);
    chat.append(message);
    return message;
  }

  function addSpeech(message, answer) {
    const play = document.createElement("button");
    play.type = "button";
    play.textContent = "Escuchar respuesta";
    const audioStatus = document.createElement("p");
    audioStatus.setAttribute("role", "status");
    audioStatus.hidden = true;
    message.append(play, audioStatus);

    async function loadAudio() {
      play.disabled = true;
      play.textContent = "Generando audio…";
      audioStatus.hidden = true;
      try {
        const response = await post("/speech", { text: answer.text, ticket: answer.speech_ticket });
        const audio = document.createElement("audio");
        audio.controls = true;
        const source = URL.createObjectURL(await response.blob());
        audio.src = source;
        window.addEventListener("pagehide", (event) => {
          if (!event.persisted) URL.revokeObjectURL(source);
        });
        play.replaceWith(audio);
        await audio.play().catch(() => {
          audioStatus.textContent = "Pulsa reproducir en el control de audio.";
          audioStatus.hidden = false;
        });
      } catch (error) {
        audioStatus.textContent = error.message;
        audioStatus.hidden = false;
      } finally {
        play.disabled = false;
        play.textContent = "Escuchar respuesta";
      }
    }

    play.addEventListener("click", loadAudio);
    if (autoplay.checked) void loadAudio();
  }

  // Guarda la respuesta como archivo de Nextcloud escrito por la cuenta
  // "Asistente IA" de la empresa y compartido con quien pregunta.
  function addSave(message, answer) {
    const wrap = document.createElement("div");
    wrap.className = "save";
    const name = document.createElement("input");
    name.type = "text";
    name.maxLength = 80;
    name.placeholder = "Nombre del archivo (.md, .txt, .docx, .xlsx, .csv o .pdf)";
    name.setAttribute("aria-label", "Nombre del archivo");
    const save = document.createElement("button");
    save.type = "button";
    save.textContent = "Guardar en Archivos";
    const saveStatus = document.createElement("p");
    saveStatus.setAttribute("role", "status");
    saveStatus.hidden = true;
    wrap.append(name, save, saveStatus);
    message.append(wrap);
    save.addEventListener("click", async () => {
      save.disabled = true;
      saveStatus.hidden = true;
      try {
        const response = await post("/save", { text: answer.text, ticket: answer.speech_ticket, name: name.value });
        const saved = await response.json();
        saveStatus.textContent = "Guardado como «" + saved.name + "». Lo verás en Archivos, en Compartido contigo.";
      } catch (error) {
        saveStatus.textContent = error.message;
      } finally {
        saveStatus.hidden = false;
        save.disabled = false;
      }
    });
  }

  // Propuesta de crear o editar un archivo: se ve completa y solo se ejecuta al aprobarla.
  function addAction(message, answer) {
    let action;
    try {
      action = JSON.parse(answer.action);
    } catch (error) {
      return;
    }
    const box = document.createElement("div");
    box.className = "save";
    const summary = document.createElement("p");
    summary.style.flexBasis = "100%";
    if (action.accion === "agendar" && action.reunion) {
      const reunion = action.reunion;
      summary.textContent = "Programar videoconferencia «" + reunion.titulo + "»:\nInicio: " + reunion.inicio.replace("T", " ") +
        "\nDuración: " + reunion.minutos + " min\nInvitados: " + ((reunion.invitados || []).join(", ") || "(ninguno)") +
        "\nSe creará en tu Calendario de Nextcloud con el enlace de una sala de Jitsi.";
    } else {
      summary.textContent = action.accion === "crear"
        ? "Crear «" + action.nombre + "»:\n" + action.contenido
        : "Editar «" + action.nombre + "»:\nCambiar: " + action.buscar + "\nPor: " + (action.reemplazar || "(vacío)");
    }
    const apply = document.createElement("button");
    apply.type = "button";
    apply.textContent = "Aplicar";
    const discard = document.createElement("button");
    discard.type = "button";
    discard.textContent = "Descartar";
    const result = document.createElement("p");
    result.setAttribute("role", "status");
    result.hidden = true;
    box.append(summary, apply, discard, result);
    message.append(box);
    apply.addEventListener("click", async () => {
      apply.disabled = discard.disabled = true;
      try {
        const response = await post("/apply", { action: answer.action, ticket: answer.action_ticket });
        const done = await response.json();
        result.textContent = done.message || "Hecho.";
        summary.remove();
        apply.remove();
        discard.remove();
      } catch (error) {
        result.textContent = error.message;
        apply.disabled = false;
        discard.disabled = false;
      }
      result.hidden = false;
    });
    discard.addEventListener("click", () => box.remove());
  }

  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    const text = question.value.trim();
    if (!text) return;
    send.disabled = question.disabled = true;
    status.textContent = "Esperando respuesta…";
    status.hidden = false;
    const message = addMessage("user", text);
    const messages = [...history, { role: "user", text }];
    try {
      const response = await post("/chat", { messages });
      const answer = await response.json();
      const reply = addMessage("assistant", answer.text);
      history = [...messages, { role: "assistant", text: answer.text }].slice(-4);
      question.value = "";
      status.hidden = true;
      addSpeech(reply, answer);
      if (answer.can_save) addSave(reply, answer);
      if (answer.action) addAction(reply, answer);
    } catch (error) {
      message.remove();
      status.textContent = error.message;
    } finally {
      send.disabled = question.disabled = false;
      question.focus();
    }
  });
}
