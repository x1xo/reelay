(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);
  let currentUser = null;
  let activeQR = null;

  function getCookie(name) {
    const parts = document.cookie.split(";").map((s) => s.trim());
    for (const p of parts) {
      if (p.startsWith(name + "=")) {
        return decodeURIComponent(p.slice(name.length + 1));
      }
    }
    return "";
  }

  async function api(path, options = {}) {
    const headers = Object.assign({}, options.headers || {});
    const method = (options.method || "GET").toUpperCase();
    if (options.body && typeof options.body === "object") {
      headers["Content-Type"] = "application/json";
      options.body = JSON.stringify(options.body);
    }
    if (["POST", "PUT", "PATCH", "DELETE"].includes(method)) {
      const csrf = getCookie("reelay_csrf");
      if (csrf) headers["X-CSRF-Token"] = csrf;
    }
    const res = await fetch(path, Object.assign({ credentials: "same-origin" }, options, { headers }));
    if (res.status === 401 && !path.includes("/auth/login")) {
      showLogin();
      throw new Error("Unauthorized");
    }
    if (res.status === 204) return null;
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error((data && data.error && data.error.message) || `Request failed (${res.status})`);
    }
    return data;
  }

  function formatBytes(bytes) {
    if (!bytes) return "0 B";
    const units = ["B", "KB", "MB", "GB", "TB"];
    let i = 0;
    let n = bytes;
    while (n >= 1024 && i < units.length - 1) {
      n /= 1024;
      i++;
    }
    return `${n.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
  }

  function formatTime(iso) {
    if (!iso) return "—";
    try {
      return new Date(iso).toLocaleString();
    } catch {
      return iso;
    }
  }

  function showLogin() {
    $("login-view").hidden = false;
    $("app-view").hidden = true;
  }

  function showApp(user) {
    currentUser = user;
    $("whoami").textContent = user.display_name;
    $("login-view").hidden = true;
    $("app-view").hidden = false;
    refreshAll();
  }

  async function refreshAll() {
    await Promise.all([loadOverview(), loadUsers()]);
  }

  async function loadOverview() {
    const ov = await api("/api/v1/admin/overview");
    $("stat-users").textContent = `${ov.users_active} / ${ov.users_total}`;
    $("stat-media").textContent = String(ov.media_total);
    $("stat-used").textContent = formatBytes(ov.storage_used);
    $("stat-free").textContent = ov.disk && ov.disk.avail_bytes ? formatBytes(ov.disk.avail_bytes) : "—";
  }

  async function loadUsers() {
    const data = await api("/api/v1/admin/users");
    const tbody = $("users-tbody");
    tbody.replaceChildren();
    for (const u of data.users) {
      const tr = document.createElement("tr");

      const tdUser = document.createElement("td");
      const nameEl = document.createElement("strong");
      nameEl.textContent = u.display_name;
      tdUser.appendChild(nameEl);
      if (u.email) {
        const sub = document.createElement("span");
        sub.className = "user-sub";
        sub.textContent = u.email;
        tdUser.appendChild(sub);
      }

      const tdRole = document.createElement("td");
      tdRole.textContent = u.role;

      const tdStatus = document.createElement("td");
      const st = document.createElement("span");
      st.className = "status-tag" + (u.status === "disabled" ? " status-disabled" : "");
      st.textContent = u.status;
      tdStatus.appendChild(st);

      const tdStorage = document.createElement("td");
      tdStorage.textContent = u.storage_quota_bytes
        ? `${formatBytes(u.storage_used_bytes)} / ${formatBytes(u.storage_quota_bytes)}`
        : formatBytes(u.storage_used_bytes);

      const tdDevices = document.createElement("td");
      const devBtn = document.createElement("button");
      devBtn.type = "button";
      devBtn.className = "btn btn-ghost btn-sm";
      devBtn.textContent = `${u.active_device_count} active`;
      devBtn.addEventListener("click", () => openDevices(u));
      tdDevices.appendChild(devBtn);

      const tdPw = document.createElement("td");
      tdPw.textContent = u.password_login_enabled ? "Enabled" : "QR only";

      const tdActions = document.createElement("td");
      tdActions.className = "actions-cell";

      if (u.status === "active") {
        const qrBtn = document.createElement("button");
        qrBtn.type = "button";
        qrBtn.className = "btn btn-primary btn-sm";
        qrBtn.textContent = "Login QR";
        qrBtn.addEventListener("click", () => showQR(u));
        tdActions.appendChild(qrBtn);
      }

      const toggleBtn = document.createElement("button");
      toggleBtn.type = "button";
      toggleBtn.className = "btn btn-ghost btn-sm";
      toggleBtn.textContent = u.status === "active" ? "Disable" : "Enable";
      toggleBtn.addEventListener("click", async () => {
        const nextStatus = u.status === "active" ? "disabled" : "active";
        if (nextStatus === "disabled" && !confirm(`Disable ${u.display_name} and revoke all active sessions?`)) return;
        try {
          await api(`/api/v1/admin/users/${u.id}`, { method: "PATCH", body: { status: nextStatus } });
          await refreshAll();
        } catch (err) {
          alert(err.message);
        }
      });
      tdActions.appendChild(toggleBtn);

      if (currentUser && u.id !== currentUser.id) {
        const delBtn = document.createElement("button");
        delBtn.type = "button";
        delBtn.className = "btn btn-danger btn-sm";
        delBtn.textContent = "Delete";
        delBtn.addEventListener("click", async () => {
          if (!confirm(`Permanently delete ${u.display_name} and ALL of their backed-up media? This cannot be undone.`)) return;
          try {
            await api(`/api/v1/admin/users/${u.id}`, { method: "DELETE" });
            await refreshAll();
          } catch (err) {
            alert(err.message);
          }
        });
        tdActions.appendChild(delBtn);
      }

      tr.append(tdUser, tdRole, tdStatus, tdStorage, tdDevices, tdPw, tdActions);
      tbody.appendChild(tr);
    }
  }

  async function loadAudit() {
    const data = await api("/api/v1/admin/audit-logs?limit=150");
    const tbody = $("audit-tbody");
    tbody.replaceChildren();
    for (const l of data.logs) {
      const tr = document.createElement("tr");
      const c1 = document.createElement("td");
      c1.textContent = formatTime(l.created_at);
      const c2 = document.createElement("td");
      c2.textContent = l.action;
      const c3 = document.createElement("td");
      c3.textContent = l.actor_name || l.actor_user_id || "system";
      const c4 = document.createElement("td");
      c4.textContent = `${l.target_type} ${l.target_id ? l.target_id.slice(0, 8) : ""}`.trim();
      const c5 = document.createElement("td");
      c5.textContent = l.ip_address || "—";
      tr.append(c1, c2, c3, c4, c5);
      tbody.appendChild(tr);
    }
  }

  async function showQR(user) {
    try {
      const qr = await api(`/api/v1/admin/users/${user.id}/qr`, { method: "POST", body: { ttl_seconds: 600 } });
      activeQR = { userId: user.id, tokenId: qr.token_id };
      $("qr-title").textContent = `Login QR for ${user.display_name}`;
      $("qr-image").src = `data:image/png;base64,${qr.qr_png_base64}`;
      $("qr-expiry").textContent = `Expires at ${formatTime(qr.expires_at)}`;
      $("qr-dialog").showModal();
    } catch (err) {
      alert(err.message);
    }
  }

  async function openDevices(user) {
    try {
      const data = await api(`/api/v1/admin/users/${user.id}/devices`);
      $("devices-title").textContent = `Devices for ${user.display_name}`;
      const list = $("devices-list");
      list.replaceChildren();
      if (!data.devices.length) {
        const empty = document.createElement("p");
        empty.className = "muted";
        empty.textContent = "No paired devices yet.";
        list.appendChild(empty);
      }
      for (const d of data.devices) {
        const row = document.createElement("div");
        row.className = "device-row";
        const info = document.createElement("div");
        const title = document.createElement("strong");
        title.textContent = d.device_name;
        const meta = document.createElement("span");
        meta.className = "user-sub";
        meta.textContent = d.revoked_at
          ? `Revoked ${formatTime(d.revoked_at)}`
          : `Last seen ${formatTime(d.last_seen_at)}`;
        info.append(title, meta);
        row.appendChild(info);
        if (!d.revoked_at) {
          const btn = document.createElement("button");
          btn.type = "button";
          btn.className = "btn btn-danger btn-sm";
          btn.textContent = "Revoke";
          btn.addEventListener("click", async () => {
            try {
              await api(`/api/v1/admin/users/${user.id}/devices/${d.id}/revoke`, { method: "POST" });
              await openDevices(user);
              await loadUsers();
            } catch (err) {
              alert(err.message);
            }
          });
          row.appendChild(btn);
        }
        list.appendChild(row);
      }
      $("devices-dialog").showModal();
    } catch (err) {
      alert(err.message);
    }
  }

  // Event bindings.
  $("login-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    $("login-error").hidden = true;
    try {
      const data = await api("/api/v1/auth/login", {
        method: "POST",
        body: {
          email: $("login-email").value,
          password: $("login-password").value,
          device_name: "Admin Web Console",
          cookie_session: true,
        },
      });
      if (data.user.role !== "admin") {
        await api("/api/v1/auth/logout", { method: "POST" }).catch(() => {});
        throw new Error("Admin privileges are required.");
      }
      $("login-password").value = "";
      showApp(data.user);
    } catch (err) {
      $("login-error").textContent = err.message;
      $("login-error").hidden = false;
    }
  });

  $("logout-btn").addEventListener("click", async () => {
    await api("/api/v1/auth/logout", { method: "POST" }).catch(() => {});
    currentUser = null;
    showLogin();
  });

  document.querySelectorAll(".tab").forEach((tab) => {
    tab.addEventListener("click", async () => {
      document.querySelectorAll(".tab").forEach((t) => t.classList.remove("active"));
      tab.classList.add("active");
      const name = tab.dataset.tab;
      $("tab-users").hidden = name !== "users";
      $("tab-audit").hidden = name !== "audit";
      if (name === "audit") await loadAudit();
    });
  });

  $("refresh-audit-btn").addEventListener("click", loadAudit);
  $("open-create-btn").addEventListener("click", () => {
    $("cu-error").hidden = true;
    $("create-user-form").reset();
    $("cu-pw-group").hidden = true;
    $("create-user-dialog").showModal();
  });

  $("cu-pw-enabled").addEventListener("change", (e) => {
    $("cu-pw-group").hidden = !e.target.checked;
  });

  $("create-user-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    $("cu-error").hidden = true;
    const quotaVal = $("cu-quota").value.trim();
    const body = {
      display_name: $("cu-name").value.trim(),
      email: $("cu-email").value.trim(),
      role: $("cu-role").value,
      password_login_enabled: $("cu-pw-enabled").checked,
      password: $("cu-password").value,
    };
    if (quotaVal !== "") {
      body.storage_quota_bytes = Math.round(Number(quotaVal) * 1024 * 1024 * 1024);
    }
    try {
      await api("/api/v1/admin/users", { method: "POST", body });
      $("create-user-dialog").close();
      await refreshAll();
    } catch (err) {
      $("cu-error").textContent = err.message;
      $("cu-error").hidden = false;
    }
  });

  $("qr-revoke-btn").addEventListener("click", async () => {
    if (!activeQR) return;
    try {
      await api(`/api/v1/admin/users/${activeQR.userId}/qr/${activeQR.tokenId}`, { method: "DELETE" });
      activeQR = null;
      $("qr-dialog").close();
    } catch (err) {
      alert(err.message);
    }
  });

  document.querySelectorAll("[data-close]").forEach((btn) => {
    btn.addEventListener("click", () => {
      const dlg = $(btn.dataset.close);
      if (dlg) dlg.close();
      if (btn.dataset.close === "qr-dialog") {
        $("qr-image").removeAttribute("src");
        activeQR = null;
      }
    });
  });

  // Boot check existing HttpOnly session.
  (async () => {
    try {
      const me = await api("/api/v1/me");
      if (me && me.user && me.user.role === "admin") {
        showApp(me.user);
      } else {
        showLogin();
      }
    } catch {
      showLogin();
    }
  })();
})();
