// SPDX-FileCopyrightText: 2026 Kent Lin, Luis Quillas, Jeniffer Castillo
// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
(function () {
  "use strict";
  const form = document.getElementById("meeting");
  if (!form) { return; }
  const tenant = document.body.dataset.tenant || "";
  const result = document.getElementById("result");
  const day = document.getElementById("day");
  day.min = new Date(Date.now() - new Date().getTimezoneOffset() * 60000).toISOString().slice(0, 10);

  function show(text, link, failed) {
    result.hidden = false;
    result.className = failed ? "notice error" : "notice";
    result.textContent = text;
    if (link) {
      result.append(" ");
      const anchor = document.createElement("a");
      anchor.href = link;
      anchor.textContent = link;
      anchor.target = "_blank";
      anchor.rel = "noopener";
      result.append(anchor);
    }
  }

  form.addEventListener("submit", async function (event) {
    event.preventDefault();
    const guests = document.getElementById("guests").value.split(/[\s,;]+/).filter(Boolean);
    const body = {
      titulo: document.getElementById("title").value,
      inicio: day.value + "T" + document.getElementById("time").value,
      minutos: Number(document.getElementById("minutes").value),
      invitados: guests
    };
    const button = document.getElementById("create");
    button.disabled = true;
    show("Programando…");
    try {
      const response = await fetch("/airi/api/" + encodeURIComponent(tenant) + "/meeting", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body)
      });
      const data = await response.json().catch(function () { return {}; });
      if (!response.ok) { throw new Error(data.error || data.message || "No se pudo programar."); }
      show(data.message ? data.message.replace(/ Enlace: .*$/, "") + " Enlace:" : "Programada.", data.url);
      form.reset();
    } catch (error) {
      show(error.message, "", true);
    } finally {
      button.disabled = false;
    }
  });
}());
