// SPDX-FileCopyrightText: 2026 Kent Lin, Luis Quillas, Jeniffer Castillo
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Capa del escenario de AIRI: muestra la propuesta de archivo del asistente
// (crear o editar) y solo la ejecuta cuando la persona pulsa Aplicar.
(() => {
  const tenant = new URLSearchParams(location.search).get("tenant");
  if (!tenant) return;
  const endpoint = "/airi/api/" + encodeURIComponent(tenant);
  let shown = "";
  let card = null;
  let busy = false;

  async function call(path, options) {
    const response = await fetch(endpoint + path, options);
    const body = response.status === 204 ? {} : await response.json().catch(() => ({}));
    if (!response.ok) throw new Error((body && body.error) || "No se pudo completar la acción.");
    return body;
  }

  const post = (path, body) =>
    call(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body || {}) });

  function line(parent, label, value) {
    const row = document.createElement("div");
    const strong = document.createElement("strong");
    strong.textContent = label + " ";
    const text = document.createElement("span");
    text.textContent = value;
    text.style.whiteSpace = "pre-wrap";
    row.append(strong, text);
    parent.append(row);
  }

  // shown no se borra al cerrar mientras la propuesta siga pendiente: si no,
  // cada consulta volvería a dibujar la tarjeta y perdería el desplazamiento.
  function close() {
    if (card) card.remove();
    card = null;
  }

  function render(pending) {
    close();
    const action = JSON.parse(pending.action);
    card = document.createElement("section");
    card.setAttribute("role", "dialog");
    card.setAttribute("aria-label", "Propuesta del asistente");
    card.style.cssText =
      "position:fixed;right:1rem;bottom:1rem;z-index:2147483647;max-width:min(28rem,92vw);max-height:70vh;overflow:auto;" +
      "background:#fff;color:#111;border:1px solid #888;border-radius:.6rem;padding:.9rem;font:14px/1.4 system-ui,sans-serif;" +
      "box-shadow:0 6px 24px rgba(0,0,0,.3)";
    const title = document.createElement("h2");
    title.style.cssText = "margin:0 0 .5rem;font-size:1rem";
    const meeting = action.accion === "agendar" && action.reunion ? action.reunion : null;
    title.textContent = meeting ? "El asistente quiere programar una videoconferencia"
      : action.accion === "crear" ? "El asistente quiere crear un archivo" : "El asistente quiere editar un archivo";
    card.append(title);
    if (meeting) {
      line(card, "Título:", meeting.titulo);
      line(card, "Inicio:", meeting.inicio.replace("T", " "));
      line(card, "Duración:", meeting.minutos + " min");
      line(card, "Invitados:", (meeting.invitados || []).join(", ") || "(ninguno)");
      line(card, "Dónde:", "Tu Calendario de Nextcloud, con una sala de Jitsi");
    } else {
      line(card, "Archivo:", action.nombre);
    }
    if (meeting) {
      // la reunión no tiene más campos
    } else if (action.accion === "crear") {
      line(card, "Contenido:", action.contenido);
    } else {
      line(card, "Cambiar:", action.buscar);
      line(card, "Por:", action.reemplazar || "(vacío)");
    }
    const status = document.createElement("p");
    status.setAttribute("role", "status");
    status.style.margin = ".5rem 0 0";
    status.hidden = true;
    const buttons = document.createElement("div");
    buttons.style.cssText = "display:flex;gap:.5rem;margin-top:.7rem;position:sticky;bottom:-.9rem;background:#fff;padding:.5rem 0";
    const apply = document.createElement("button");
    apply.type = "button";
    apply.textContent = "Aplicar";
    const discard = document.createElement("button");
    discard.type = "button";
    discard.textContent = "Descartar";
    for (const button of [apply, discard]) button.style.cssText = "padding:.4rem .8rem;border-radius:.4rem;border:1px solid #444;cursor:pointer;font:inherit";
    apply.style.background = "#1f6feb";
    apply.style.color = "#fff";
    buttons.append(apply, discard);
    card.append(buttons, status);
    document.body.append(card);
    apply.addEventListener("click", async () => {
      apply.disabled = discard.disabled = true;
      busy = true;
      try {
        const done = await post("/apply", { action: pending.action, ticket: pending.ticket });
        status.textContent = done.message || "Hecho.";
        status.hidden = false;
        buttons.remove();
        status.scrollIntoView({ block: "nearest" });
        setTimeout(close, 2500);
      } catch (error) {
        status.textContent = error.message;
        status.hidden = false;
        discard.disabled = false;
      } finally {
        busy = false;
      }
    });
    discard.addEventListener("click", async () => {
      await post("/dismiss").catch(() => {});
      close();
    });
  }

  async function poll() {
    if (document.hidden || busy) return;
    try {
      const pending = await call("/pending");
      if (!pending.action) shown = "";
      if (pending.action && pending.action !== shown) {
        shown = pending.action;
        render(pending);
      }
    } catch (error) {
      // Sin sesión o sin permisos: la capa no muestra nada.
    }
  }

  setInterval(poll, 2000);
})();
