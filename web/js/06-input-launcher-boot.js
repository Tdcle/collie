  // ───────────────────────────── input
  // Keystrokes go out one request at a time, in order; text typed while one
  // is on its way rides along in the next.
  let sendChain = Promise.resolve(), sendTail = null;
  function sendToPane(kind, body) {
    if (!current) return;
    const url = paneURL(current, kind);
    if (kind === "text" && sendTail && sendTail.url === url && !sendTail.started) {
      sendTail.body.text += body.text;
      return sendTail.done;
    }
    const op = { url, body, started: false };
    op.done = sendChain = sendChain.then(() => {
      op.started = true;
      if (sendTail === op) sendTail = null;
      return api(url, { body: op.body });
    }).catch((e) => toast(e.message));
    sendTail = kind === "text" ? op : null;
    return op.done;
  }
  const sendKeys = (keys) => sendToPane("keys", { keys });
  const sendText = (text) => sendToPane("text", { text });

  function grow(el) {
    el.style.height = "auto";
    el.style.height = Math.min(el.scrollHeight, innerHeight * 0.4) + "px";
    if (typeof el._syncMirror === "function") el._syncMirror();
  }
  // Files go to the machine where the agent runs, then their paths ride
  // along in the message (agents read images and files by path).
  function uploadFileToMachine(file, name, m) {
    const up = routeReq(`/api/uploads?name=${encodeURIComponent(name)}${m ? "&machine=" + encodeURIComponent(m) : ""}`);
    beginPendingUpload();
    return fetch(up.url, {
      method: "POST", body: file, credentials: up.hub ? "omit" : "same-origin",
      headers: up.hub ? { Authorization: "Bearer " + up.hub.token } : {},
    }).then(async (res) => {
      const d = await res.json().catch(() => ({}));
      if (!res.ok) throw new Error(d.error || res.statusText);
      return d.path;
    }).finally(() => endPendingUpload());
  }
  // ───────────────────────────── smart link paste & link cards
  const LINK_ICONS = {
    github: GH_ICO,
    paper: `<svg viewBox="0 0 24 24"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6M8 13h8M8 17h5"/></svg>`,
    doc: `<svg viewBox="0 0 24 24"><rect x="4" y="3" width="16" height="18" rx="2.5"/><path d="M8 8h8M8 12h8M8 16h5"/></svg>`,
    video: `<svg viewBox="0 0 24 24"><rect x="2.5" y="5" width="19" height="14" rx="3"/><polygon points="10 9 15.5 12 10 15" fill="currentColor" stroke="none"/></svg>`,
    local: `<svg viewBox="0 0 24 24"><rect x="3" y="4" width="18" height="16" rx="2.5"/><path d="M7 9l3 3-3 3M12 15h5"/></svg>`,
    web: `<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="9"/><path d="M3.5 9h17M3.5 15h17M12 3a14.5 14.5 0 0 0 0 18M12 3a14.5 14.5 0 0 1 0 18"/></svg>`,
    ext: `<svg class="lc-ext" viewBox="0 0 24 24"><path d="M7 17L17 7M9 7h8v8"/></svg>`,
  };
  const linkTitleMem = new Map();
  function parseSmartLink(rawUrl, hintTitle = "") {
    let u;
    try { u = new URL(rawUrl); } catch { return null; }
    if (u.protocol !== "http:" && u.protocol !== "https:") return null;
    const host = u.hostname.replace(/^www\./i, "").toLowerCase();
    const portPart = u.port ? ":" + u.port : "";
    const hostLabel = host + portPart;
    let decPath = "";
    try { decPath = decodeURIComponent(u.pathname || ""); } catch { decPath = u.pathname || ""; }
    const segs = decPath.split("/").filter(Boolean);
    let kind = "web";
    let fallback = hostLabel;
    if (host === "github.com" || host.endsWith(".github.com")) {
      kind = "github";
      if (segs.length >= 2) {
        const repo = `${segs[0]}/${segs[1]}`;
        if (segs[2] === "pull" && segs[3]) fallback = `${repo} · PR #${segs[3]}`;
        else if (segs[2] === "issues" && segs[3]) fallback = `${repo} · Issue #${segs[3]}`;
        else if (segs[2] === "commit" && segs[3]) fallback = `${repo} @ ${segs[3].slice(0, 7)}`;
        else if (segs[2] === "compare" && segs[3]) fallback = `${repo} · ${segs[3]}`;
        else if (segs[2] === "releases" && segs[4]) fallback = `${repo} · ${segs[4]}`;
        else if ((segs[2] === "blob" || segs[2] === "tree") && segs.length >= 4) fallback = `${repo} · ${segs.slice(3).join("/")}`;
        else fallback = segs.length > 2 ? `${repo} · ${segs.slice(2).join("/")}` : repo;
      }
    } else if (host.includes("arxiv.org") || host === "doi.org" || host.includes("openreview.net")) {
      kind = "paper";
      fallback = host.includes("arxiv.org") && segs.length >= 2 ? `arXiv:${segs[segs.length - 1].replace(/\.pdf$/i, "")}` : (segs.join("/") || hostLabel);
    } else if (host.includes("feishu.cn") || host.includes("larksuite.com") || host.includes("larkoffice.com") || host.includes("notion.so") || host.includes("docs.google.com")) {
      kind = "doc";
      fallback = segs.length ? `${host.split(".")[0]} · ${segs.slice(0, 2).join("/")}` : hostLabel;
    } else if (host.includes("youtube.com") || host === "youtu.be" || host.includes("bilibili.com")) {
      kind = "video";
      fallback = segs.length ? `${hostLabel} · ${segs[segs.length - 1]}` : hostLabel;
    } else if (host === "localhost" || /^(?:127\.|10\.|192\.168\.|172\.(?:1[6-9]|2\d|3[01])\.)/.test(host)) {
      kind = "local";
      fallback = hostLabel + (decPath && decPath !== "/" ? decPath : "");
    } else if (segs.length) {
      const tail = segs.slice(-2).join("/");
      fallback = tail.length > 44 ? tail.slice(0, 42) + "…" : `${hostLabel}/${tail}`;
    }
    if (fallback.length > 68) fallback = fallback.slice(0, 66) + "…";
    const cached = linkTitleMem.get(u.href);
    const cleanHint = String(hintTitle || "").trim();
    const initialTitle = cached || (cleanHint && cleanHint !== u.href && !/^https?:\/\//i.test(cleanHint) ? cleanHint : "");
    return {
      url: u.href,
      host: hostLabel,
      kind,
      title: initialTitle || fallback,
      isFallback: !initialTitle,
    };
  }
  function unfurlLinkTitle(item, onUpdate) {
    if (!item || !item.isFallback) return;
    if (linkTitleMem.has(item.url)) {
      item.title = linkTitleMem.get(item.url);
      item.isFallback = false;
      onUpdate?.();
      return;
    }
    api(`/api/link-meta?url=${encodeURIComponent(item.url)}`).then((res) => {
      if (res && res.title && String(res.title).trim()) {
        const t = String(res.title).trim();
        linkTitleMem.set(item.url, t);
        item.title = t;
        item.isFallback = false;
        onUpdate?.();
      }
    }).catch(() => {});
  }
  function extractClipboardStandaloneLinks(clipboardData) {
    if (!clipboardData) return null;
    const text = (clipboardData.getData("text/plain") || "").trim();
    const html = (clipboardData.getData("text/html") || "").trim();
    // Single rich HTML anchor copied from browser/docs (`<a href="https://...">Title</a>`)
    if (html && (!text || /^https?:\/\/\S+$/i.test(text))) {
      const m = html.match(/^\s*(?:<meta[^>]*>\s*)*<a\b[^>]*\bhref=["'](https?:\/\/[^"']+)["'][^>]*>([\s\S]*?)<\/a>\s*$/i);
      if (m) {
        const label = m[2].replace(/<[^>]+>/g, "").replace(/\s+/g, " ").trim();
        const parsed = parseSmartLink(m[1], label);
        if (parsed) return [parsed];
      }
    }
    if (!text) return null;
    // Check if clipboard text consists solely of 1..8 HTTP(S) URLs separated by whitespace/newlines
    const tokens = text.split(/\s+/).filter(Boolean);
    if (!tokens.length || tokens.length > 8) return null;
    const out = [];
    for (const tok of tokens) {
      if (!/^https?:\/\/[^\s<>"]+$/i.test(tok)) return null;
      const parsed = parseSmartLink(tok);
      if (!parsed) return null;
      out.push(parsed);
    }
    return out;
  }
  function cursorInsideBackticks(ta) {
    if (!ta) return false;
    const before = ta.value.slice(0, ta.selectionStart || 0);
    const fences = (before.match(/```/g) || []).length;
    if (fences % 2 === 1) return true;
    const lineStart = before.lastIndexOf("\n") + 1;
    const ticks = (before.slice(lineStart).match(/`/g) || []).length;
    return ticks % 2 === 1;
  }

  function openPendingImagePreview(files, clickedIdx) {
    if (!Array.isArray(files) || typeof openPendingLightbox !== "function") return false;
    const target = files[clickedIdx];
    if (!target || target.removed || !target.isImage || !target.thumb || target.thumbFailed) return false;
    const items = [];
    let activeIdx = -1;
    for (let i = 0; i < files.length; i++) {
      const f = files[i];
      if (!f || f.removed || !f.isImage || !f.thumb || f.thumbFailed) continue;
      if (i === clickedIdx) activeIdx = items.length;
      const info = f.err
        ? `上传失败 · ${f.err}`
        : (f.size ? fmtSize(f.size) : "待发送图片");
      items.push({ url: f.thumb, title: f.name || "image.png", alt: f.name || "", info, pending: true });
    }
    if (!items.length || activeIdx < 0) return false;
    return openPendingLightbox(items, activeIdx);
  }
  function bindFiles(form, machine) {
    const box = $(".files", form), picker = $('input[type="file"]', form);
    form._files = [];
    form._links = [];
    const ta = $("textarea", form);
    const origPlaceholder = ta?.placeholder || "";
    const draw = () => {
      const hasAny = (form._links.length + form._files.length) > 0;
      box.hidden = !hasAny;
      const linksHTML = form._links.map((l, i) => `<span class="file link-chip" title="${esc(l.url)}">`
        + `<a class="lc-open" href="${esc(l.url)}" target="_blank" rel="noopener noreferrer">`
        + `<span class="lc-ico">${LINK_ICONS[l.kind] || LINK_ICONS.web}</span>`
        + `<span class="lc-body"><span class="lc-title">${esc(l.title)}</span><span class="lc-host">${esc(l.host)}</span></span>`
        + `${LINK_ICONS.ext}</a>`
        + `<button type="button" class="lc-as-txt" data-link-txt="${i}" title="转为输入框纯文本">T</button>`
        + `<button type="button" data-rm-link="${i}" title="移除链接">×</button></span>`).join("");
      const filesHTML = form._files.map((f, i) => {
        const canPreview = Boolean(f.isImage && f.thumb && !f.thumbFailed);
        const media = canPreview
          ? `<img class="fi-thumb" src="${f.thumb}" alt="" data-fi="${i}">`
          : `<svg viewBox="0 0 24 24"><path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5"/></svg>`;
        const previewAttr = canPreview ? ` data-fi-preview="${i}"` : "";
        return `<span class="file ${f.err ? "err" : f.path ? "" : "busy"}"${previewAttr} title="${esc(f.err || f.path || "上传中…")}">
        ${media}
        <span class="fn">${esc(f.name)}</span><span class="fs">${f.err ? "失败" : f.path ? fmtSize(f.size) : "上传中"}</span>
        <button type="button" data-rm="${i}" title="移除" aria-label="移除 ${esc(f.name)}">×</button></span>`;
      }).join("");
      box.innerHTML = linksHTML + filesHTML;
      if (ta && !ta.disabled && origPlaceholder) {
        if (form._links.length && !ta.value) {
          ta.placeholder = "输入对链接的指令说明，或直接回车发送…";
        } else if (ta.placeholder === "输入对链接的指令说明，或直接回车发送…") {
          ta.placeholder = origPlaceholder;
        }
      }
      syncComposerBtn(form);
      recheckPendingBuild?.();
    };
    const addLinks = (items) => {
      let added = false;
      for (const item of items) {
        if (form._links.some((x) => x.url === item.url)) continue;
        form._links.push(item);
        added = true;
        unfurlLinkTitle(item, draw);
      }
      if (added) draw();
      return added;
    };
    const add = (list) => {
      const m = machine();
      for (const file of list) {
        const name = file.name || "粘贴的图片.png";
        const isImage = Boolean(file.type?.startsWith("image/") || IMG_EXT.test(name));
        let thumb = "";
        if (isImage) {
          try { thumb = URL.createObjectURL(file); } catch { thumb = ""; }
        }
        const f = { name, size: file.size, machine: m, rawFile: file, isImage, thumb, thumbFailed: false, removed: false };
        f.done = uploadFileToMachine(file, f.name, m).then((p) => { f.path = p; })
          .catch((err) => { f.err = err.message; toast(`${f.name}：${err.message}`, "attn"); }).finally(draw);
        form._files.push(f);
      }
      draw();
    };
    $(".attach", form).addEventListener("click", () => picker.click());
    picker.addEventListener("change", () => { add([...picker.files]); picker.value = ""; });
    box.addEventListener("error", (e) => {
      const img = e.target?.closest?.("img.fi-thumb");
      if (!img) return;
      const idx = +img.dataset.fi;
      const f = Number.isInteger(idx) ? form._files[idx] : null;
      if (f && !f.thumbFailed) {
        f.thumbFailed = true;
        draw();
      }
    }, true);
    box.addEventListener("click", (e) => {
      const txtIdx = e.target.closest("[data-link-txt]")?.dataset.linkTxt;
      if (txtIdx != null) {
        const [lnk] = form._links.splice(+txtIdx, 1);
        if (lnk && ta) {
          const s = ta.selectionStart ?? ta.value.length;
          const ePos = ta.selectionEnd ?? ta.value.length;
          const needLead = s > 0 && !/\s$/.test(ta.value.slice(0, s)) ? " " : "";
          const ins = needLead + lnk.url;
          ta.setRangeText(ins, s, ePos, "end");
          ta.dispatchEvent(new Event("input"));
          ta.focus();
        }
        draw();
        return;
      }
      const li = e.target.closest("[data-rm-link]")?.dataset.rmLink;
      if (li != null) {
        form._links.splice(+li, 1);
        draw();
        return;
      }
      const rmBtn = e.target.closest("[data-rm]");
      if (rmBtn) {
        const [f] = form._files.splice(+rmBtn.dataset.rm, 1);
        if (f) {
          f.removed = true;
          if (f.thumb) {
            if (typeof closeLightboxIfPendingUrl === "function") closeLightboxIfPendingUrl(f.thumb);
            try { URL.revokeObjectURL(f.thumb); } catch {}
            f.thumb = "";
          }
        }
        draw();
        return;
      }
      const previewEl = e.target.closest("[data-fi-preview]");
      if (previewEl) {
        e.preventDefault();
        openPendingImagePreview(form._files, +previewEl.dataset.fiPreview);
      }
    });
    ta.addEventListener("paste", (e) => {
      const files = [...(e.clipboardData?.files || [])];
      if (files.length) { e.preventDefault(); add(files); return; }
      if (cursorInsideBackticks(ta)) return;
      const links = extractClipboardStandaloneLinks(e.clipboardData);
      if (!links || !links.length) return;
      // Selected text + single URL -> wrap selection into Markdown link `[selected](url)`!
      const selStart = ta.selectionStart ?? 0, selEnd = ta.selectionEnd ?? 0;
      if (selEnd > selStart && links.length === 1) {
        const selected = ta.value.slice(selStart, selEnd).trim();
        if (selected && !/^https?:\/\//i.test(selected)) {
          e.preventDefault();
          ta.setRangeText(`[${selected}](${links[0].url})`, selStart, selEnd, "end");
          ta.dispatchEvent(new Event("input"));
          syncComposerBtn(form);
          return;
        }
      }
      e.preventDefault();
      addLinks(links);
    });
    form.addEventListener("dragover", (e) => {
      if (e.dataTransfer?.types?.includes("Files") || e.dataTransfer?.types?.includes("text/uri-list")) {
        e.preventDefault(); form.classList.add("drop");
      }
    });
    form.addEventListener("dragleave", () => form.classList.remove("drop"));
    form.addEventListener("drop", (e) => {
      form.classList.remove("drop");
      if (e.dataTransfer?.files?.length) {
        e.preventDefault(); add([...e.dataTransfer.files]); return;
      }
      const uriList = (e.dataTransfer?.getData("text/uri-list") || "").split(/\r?\n/).map((s) => s.trim()).filter((s) => s && !s.startsWith("#"));
      const parsed = uriList.map((u) => parseSmartLink(u)).filter(Boolean);
      if (parsed.length) {
        e.preventDefault();
        addLinks(parsed);
      }
    });
    form._drawFiles = draw;
  }
  function resolveUploadedFileMachine(files) {
    if (!Array.isArray(files) || !files.length) return "";
    const norm = (m) => {
      const v = String(m ?? "").trim();
      return (!v || v === "local" || v === "hub") ? "hub" : v;
    };
    const machines = new Set(files.map((f) => norm(f.machine)));
    return machines.size === 1 ? [...machines][0] : "";
  }
  async function withFiles(files, links, text, desiredM) {
    let out = text.trim();
    if (links.length) {
      const linkLines = links.map((l) => (l.title && !l.isFallback) ? `- [${l.title}](${l.url})` : `- ${l.url}`).join("\n");
      out = (out ? out + "\n\n" : "") + "参考链接：\n" + linkLines;
    }
    if (!files.length) return out;
    await Promise.all(files.map((f) => f.done));
    if (files.some((f) => f.err)) throw new Error("有文件没传上去，移除后再发");
    if (desiredM !== undefined) {
      await Promise.all(files.map(async (f) => {
        if (f.rawFile && f.machine !== desiredM) {
          f.path = await uploadFileToMachine(f.rawFile, f.name, desiredM);
          f.machine = desiredM;
        }
      }));
    }
    return (out ? out + "\n\n" : "") + "附件：\n" + files.map((f) => f.path).join("\n");
  }
  // Images a Collie or agent message points at (including Markdown file links)
  // show as compact thumbnails under the message, without duplicating inline [image:...].
  const IMG_PATH = /(?:^|[\s(（`"'：:])(?:file:\/\/\/?)?((?:~[\\/]|\/|[A-Za-z]:[\\/])[^\s`"'()（）<>\]]*\.(?:png|jpe?g|gif|webp|svg|bmp))(?=$|[\s)）`"'，。,;；#\]])/gim;
  const IMG_ANGLE = /<(?:file:\/\/\/?)?((?:~[\\/]|\/|[A-Za-z]:[\\/])[^>#\r\n]+\.(?:png|jpe?g|gif|webp|svg|bmp))(?:#[^>\r\n]*)?>/gi;
  function imagesIn(t) {
    const cleaned = String(t || "").replace(IMG_RUN, "")
      .replace(/!\[[^\]\n]*\]\(<[^>\r\n]+>\)/g, "")
      .replace(/!\[[^\]\n]*\]\([^)\n]+\)/g, "");
    const rawList = [
      ...[...cleaned.matchAll(IMG_ANGLE)].map((m) => m[1]),
      ...[...cleaned.matchAll(IMG_PATH)].map((m) => m[1]),
    ];
    const ps = [...new Set(rawList.map((raw) => {
      let p = raw;
      try { p = decodeURI(p); } catch {}
      return p;
    }))].slice(0, 6);
    return ps.length ? `<span class="thumbs">${ps.map((p) => thumbBtn(p)).join("")}</span>` : "";
  }
  // Markdown as one plain line, for quotes: no marks, list dashes or breaks.
  const plainLine = (t) => (t || "").split("\n").map((l) => l.replace(/^\s*(?:[-*+]|\d+\.|#+|>)\s+/, "").trim()).filter(Boolean).join(" ")
    .replace(/\*\*|__|`/g, "").replace(/\[([^\]]*)\]\([^)]*\)/g, "$1");
  // A user message's attachments & links: links as sleek cards/pills, images as thumbnails, files by name.
  function renderUserLinkCardHTML(lnk) {
    return `<a class="u-link-card" href="${esc(lnk.url)}" target="_blank" rel="noopener noreferrer" title="${esc(lnk.url)}">`
      + `<span class="lc-ico">${LINK_ICONS[lnk.kind] || LINK_ICONS.web}</span>`
      + `<span class="lc-body"><span class="lc-title">${esc(lnk.title)}</span><span class="lc-host">${esc(lnk.host)}</span></span>`
      + `${LINK_ICONS.ext}</a>`;
  }
  function applyRoleChipsToUserProse(str, hold) {
    if (!str || !str.includes("@") || typeof findRoleMentionRanges !== "function") return str;
    const codeRe = /```[\s\S]*?(?:```|$)|`[^`\n]+`/g;
    let out = "";
    let last = 0;
    const transformPlain = (seg) => {
      const ranges = findRoleMentionRanges(seg);
      if (!ranges.length) return seg;
      let res = "";
      let cur = 0;
      for (const r of ranges) {
        if (r.start > cur) res += seg.slice(cur, r.start);
        res += hold(`<span class="rm-chip">${esc(r.text)}</span>`);
        cur = r.end;
      }
      if (cur < seg.length) res += seg.slice(cur);
      return res;
    };
    let m;
    while ((m = codeRe.exec(str)) !== null) {
      if (m.index > last) out += transformPlain(str.slice(last, m.index));
      out += m[0];
      last = m.index + m[0].length;
    }
    if (last < str.length) out += transformPlain(str.slice(last));
    return out;
  }
  function formatUserProseWithLinks(rawBody, cardLinks, opts = {}) {
    if (!rawBody) return "";
    const keptLines = [];
    for (const line of rawBody.split("\n")) {
      const trimmed = line.trim();
      if (/^https?:\/\/[^\s<>"]+$/i.test(trimmed)) {
        const p = parseSmartLink(trimmed);
        if (p) {
          if (!cardLinks.some((x) => x.url === p.url)) cardLinks.push(p);
          continue;
        }
      }
      keptLines.push(line);
    }
    const joined = keptLines.join("\n").trim();
    if (!joined) return "";
    // Linkify `[label](https://...)`, inline `https://...`, and LaTeX math inside escaped user prose
    const tokens = [];
    const hold = (h) => `\u0002${tokens.push(h) - 1}\u0002`;
    let processed = MATH.extractMathSegments(
      joined.replace(/[\u0000\u0002\u0003\u0004]/g, ""),
      (html) => tokens.push(html) - 1,
      (html) => tokens.push(html) - 1,
      ""
    ).replace(/\u0000(\d+)\u0000/g, "\u0002$1\u0002").replace(/\u0003(\d+)\u0003/g, "\u0002$1\u0002");
    processed = processed
      .replace(/\[([^\]\n]+)\]\((https?:\/\/[^)\s"]+)\)/g, (_, label, u) => {
        const p = parseSmartLink(u, label);
        const ico = p ? (LINK_ICONS[p.kind] || LINK_ICONS.web) : LINK_ICONS.web;
        return hold(`<a class="u-url-pill" href="${esc(u)}" target="_blank" rel="noopener noreferrer" title="${esc(u)}">${ico}<span>${esc(label)}</span>${LINK_ICONS.ext}</a>`);
      })
      .replace(/https?:\/\/[^\s<>"，。；：、！？）」』】（「『【]+/g, (raw) => {
        const m = raw.match(/^(.*?)([.,;:!?'`)\]]*)$/);
        const cleanU = m ? m[1] : raw;
        const tail = m ? m[2] : "";
        const p = parseSmartLink(cleanU);
        if (!p) return raw;
        return hold(`<a class="u-url-pill" href="${esc(p.url)}" target="_blank" rel="noopener noreferrer" title="${esc(p.url)}">${LINK_ICONS[p.kind] || LINK_ICONS.web}<span>${esc(p.title)}</span>${LINK_ICONS.ext}</a>`) + tail;
      });
    if (opts.highlightRoles) {
      processed = applyRoleChipsToUserProse(processed, hold);
    }
    processed = withImages(esc(processed));
    return processed.replace(/\u0002(\d+)\u0002/g, (_, idx) => tokens[+idx] || "");
  }
  const expandedUserMsgs = new Set();
  document.addEventListener("click", (ev) => {
    const fb = ev.target.closest("[data-u-fold]");
    if (!fb) return;
    ev.preventDefault();
    const key = fb.dataset.uFold || "";
    const wrap = fb.closest(".u-fold");
    if (!wrap) return;
    const nextOpen = !wrap.classList.contains("expanded");
    if (key) {
      if (nextOpen) expandedUserMsgs.add(key);
      else expandedUserMsgs.delete(key);
    }
    wrap.classList.toggle("expanded", nextOpen);
    const lines = +fb.dataset.lines || 0;
    const sp = fb.querySelector("span");
    if (sp) sp.textContent = nextOpen ? "收起" : `展开全文${lines > 6 ? `（共 ${lines} 行）` : ""}`;
    if (!nextOpen) {
      const rect = wrap.getBoundingClientRect();
      if (rect.top < 70) wrap.scrollIntoView({ block: "nearest", behavior: "smooth" });
    }
  });

  function userText(t, foldKey = "", opts = {}) {
    let body = String(t || "");
    let attPaths = [];
    const attIdx = body.lastIndexOf("附件：\n");
    if (attIdx >= 0) {
      attPaths = [...new Set(body.slice(attIdx + 4).split("\n").map((p) => p.trim()).filter(Boolean))];
      body = body.slice(0, attIdx).trimEnd();
    }
    const cardLinks = [];
    const refIdx = body.lastIndexOf("参考链接：\n");
    if (refIdx >= 0) {
      const refLines = body.slice(refIdx + 6).split("\n").map((l) => l.trim()).filter(Boolean);
      let allValid = refLines.length > 0;
      const parsedRefs = [];
      for (const rl of refLines) {
        const mMd = rl.match(/^-\s*\[([^\]]+)\]\((https?:\/\/[^)\s"]+)\)\s*$/);
        const mRaw = !mMd && rl.match(/^-\s*(https?:\/\/\S+)\s*$/);
        if (mMd) {
          const p = parseSmartLink(mMd[2], mMd[1]);
          if (p) { parsedRefs.push(p); continue; }
        } else if (mRaw) {
          const p = parseSmartLink(mRaw[1]);
          if (p) { parsedRefs.push(p); continue; }
        }
        allValid = false;
        break;
      }
      if (allValid) {
        cardLinks.push(...parsedRefs);
        body = body.slice(0, refIdx).trimEnd();
      }
    }
    const proseHTML = formatUserProseWithLinks(body, cardLinks, opts);
    const lineCount = body ? body.split("\n").length : 0;
    const isLongUser = Boolean(proseHTML && (body.length > 260 || lineCount > 6));
    const effKey = foldKey || `h:${body.length}:${body.slice(0, 24)}`;
    const isOpen = expandedUserMsgs.has(effKey);
    const proseBlock = !proseHTML ? ""
      : isLongUser
        ? `<div class="u-fold${isOpen ? " expanded" : ""}"><div class="u-fold-body u-prose">${proseHTML}</div><button type="button" class="u-fold-btn" data-u-fold="${esc(effKey)}" data-lines="${lineCount}"><svg viewBox="0 0 24 24"><path d="M6 9l6 6 6-6"/></svg><span>${isOpen ? "收起" : `展开全文${lineCount > 6 ? `（共 ${lineCount} 行）` : ""}`}</span></button></div>`
        : `<div class="u-prose">${proseHTML}</div>`;
    const imgs = attPaths.filter((p) => IMG_EXT.test(p)), rest = attPaths.filter((p) => !IMG_EXT.test(p));
    const name = (p) => p.split(/[\\/]/).pop().replace(/^[0-9a-f]{6}-/, "");
    return proseBlock
      + (cardLinks.length ? `<div class="user-links${proseHTML ? " has-text" : ""}">${cardLinks.map(renderUserLinkCardHTML).join("")}</div>` : "")
      + (imgs.length ? `<span class="thumbs">${imgs.map((p) => thumbBtn(p)).join("")}</span>` : "")
      + (rest.length ? `<span class="att">${rest.map((p) => `<span>📎 ${esc(name(p))}</span>`).join("")}</span>` : "");
  }

  async function doInterruptForm(form) {
    if (!form) return;
    if (form.id === "super-composer") {
      form._sending = false;
      syncComposerBtn(form);
      await api("/api/super/router/interrupt", { body: {} });
      toast("已中止 Collie 当前处理");
      return;
    }
    if (form.id === "x-composer") {
      if (!extCur || extCur.startsWith("h:")) return;
      form._abortRequested = true;
      form._sending = false;
      const cur = ext.find((x) => x.id === extCur);
      if (cur) { cur.status = "idle"; cur.live = false; renderExt(); renderExtHead(); }
      syncComposerBtn(form);
      await api(`/api/external/${encodeURIComponent(extCur)}/interrupt`, { body: {} });
      toast("已中止当前任务");
      setTimeout(() => loadExternal().catch(() => {}), 800);
      return;
    }
    if (form.id === "composer") {
      if (!current) return;
      form._sending = false;
      syncComposerBtn(form);
      await api(paneURL(current, "interrupt"), { body: {} });
      toast("已中止当前任务");
    }
  }

  // Single bottom-right button state machine (Codex App / ChatGPT style):
  // - Running & input box empty  -> crisp Stop square (■)
  // - Input box has text/files   -> Send arrow (↑) so user can steer/interrupt with a new prompt
  // - Idle & input box empty     -> subdued disabled Send arrow (↑)
  function syncComposerBtn(form) {
    if (!form) return;
    const btn = $(".send", form), input = $("textarea", form);
    if (!btn || !input) return;
    const hasFiles = Boolean(((form._files?.length || 0) + (form._links?.length || 0)) > 0);
    const hasDraft = Boolean(input.value.trim()) || hasFiles;
    const canInput = !input.disabled;

    let running = Boolean(form._sending);
    let rawShellReady = false;
    if (form.id === "super-composer") {
      if (form._sending) {
        btn.classList.remove("is-stop");
        btn.type = "submit";
        btn.disabled = true;
        btn.title = "正在发送";
        return;
      }
      if (sup.router?.alive && (sup.router.status === "working" || sup.router.status === "starting")) running = true;
    } else if (form.id === "x-composer") {
      if (!running && extCur && !extCur.startsWith("h:")) {
        const e = ext.find((x) => x.id === extCur);
        if (e && extOnline(e) && e.live && e.status === "working" && (e.can_send || e.pid > 0 || e.kind === "agy")) {
          running = true;
        }
      }
    } else if (form.id === "composer") {
      const v = find(current);
      rawShellReady = Boolean(v && !v.is_agent);
      if ((v && (v.status === "working" || v.status === "starting")) || lastLive?.status === "working") {
        running = true;
      }
    }

    if (running && !hasDraft && !form._sending) {
      btn.classList.add("is-stop");
      btn.type = "button";
      btn.disabled = Boolean(form._interrupting);
      btn.title = "中止当前任务";
    } else {
      btn.classList.remove("is-stop");
      btn.type = "submit";
      btn.disabled = !canInput || Boolean(form._sending) || (!hasDraft && !rawShellReady);
      btn.title = running && hasDraft ? "发送补充指令（插话）" : "发送";
    }
  }

  // Smart Markdown list editing for composers (1., - , - [ ] ).
  function measureMdListIndent(s) {
    let w = 0;
    for (let i = 0; i < s.length; i++) w += s[i] === "\t" ? 4 : 1;
    return w;
  }
  function parseMdListLine(line) {
    const raw = String(line || "");
    let m = raw.match(/^([ \t]*)([-*])( +)\[([ xX])\]( +)(.*)$/);
    if (m) return { kind: "task", indent: m[1], indentWidth: measureMdListIndent(m[1]), marker: m[2], space: m[5], prefix: `${m[1]}${m[2]}${m[3]}[${m[4]}]${m[5]}`, content: m[6] };
    m = raw.match(/^([ \t]*)([-*])( +)(.*)$/);
    if (m) return { kind: "ul", indent: m[1], indentWidth: measureMdListIndent(m[1]), marker: m[2], space: m[3], prefix: `${m[1]}${m[2]}${m[3]}`, content: m[4] };
    m = raw.match(/^([ \t]*)(\d+)\.( +)(.*)$/);
    if (m) return { kind: "ol", indent: m[1], indentWidth: measureMdListIndent(m[1]), num: parseInt(m[2], 10) || 1, space: m[3], prefix: `${m[1]}${m[2]}.${m[3]}`, content: m[4] };
    return null;
  }
  function outdentMdListStr(s) { return s.startsWith("    ") ? s.slice(4) : s.startsWith("\t") ? s.slice(1) : s.replace(/^ {1,4}/, ""); }
  function mdLineIndentWidth(ln) { return measureMdListIndent((ln.match(/^[ \t]*/) || [""])[0]); }
  function findPrevOrderedNum(lines, idx, targetW) {
    for (let i = idx; i >= 0; i--) {
      if (!lines[i].trim()) return 0;
      const p = parseMdListLine(lines[i]);
      if (p) { if (p.indentWidth > targetW) continue; return p.indentWidth === targetW && p.kind === "ol" ? p.num : 0; }
      if (mdLineIndentWidth(lines[i]) > targetW) continue;
      return 0;
    }
    return 0;
  }
  function renumberOrderedRun(lines, startIdx, targetW, startNum) {
    let n = startNum;
    for (let i = startIdx; i < lines.length; i++) {
      if (!lines[i].trim()) break;
      const p = parseMdListLine(lines[i]);
      if (p) {
        if (p.indentWidth > targetW) continue;
        if (p.indentWidth < targetW || p.kind !== "ol") break;
        const exp = `${p.indent}${n++}.${p.space}${p.content}`;
        if (lines[i] !== exp) lines[i] = exp;
      } else if (mdLineIndentWidth(lines[i]) <= targetW) break;
    }
  }
  function shiftMdListSubtree(lines, idx, p, dir) {
    const oldW = p.indentWidth, newInd = dir > 0 ? `    ${p.indent}` : outdentMdListStr(p.indent), newW = measureMdListIndent(newInd);
    const nextNum = p.kind === "ol" ? findPrevOrderedNum(lines, idx - 1, newW) + 1 : 1;
    const newPrefix = p.kind === "ol" ? `${newInd}${nextNum}.${p.space}`
      : p.kind === "task" ? `${newInd}${p.prefix.slice(p.indent.length)}` : `${newInd}${p.marker}${p.space}`;
    lines[idx] = `${newPrefix}${p.content}`;
    let subEnd = idx + 1;
    for (; subEnd < lines.length && lines[subEnd].trim(); subEnd++) {
      const sp = parseMdListLine(lines[subEnd]);
      if ((sp ? sp.indentWidth : mdLineIndentWidth(lines[subEnd])) <= oldW) break;
      lines[subEnd] = dir > 0 ? `    ${lines[subEnd]}` : outdentMdListStr(lines[subEnd]);
    }
    if (dir > 0) {
      renumberOrderedRun(lines, idx + 1, oldW, findPrevOrderedNum(lines, idx - 1, oldW) + 1);
    } else {
      let n = 1;
      for (let i = idx + 1; i < lines.length && lines[i].trim(); i++) {
        const sp = parseMdListLine(lines[i]);
        const w = sp ? sp.indentWidth : mdLineIndentWidth(lines[i]);
        if (w < oldW) break;
        if (w > oldW) continue;
        if (sp && sp.kind === "ol") {
          const exp = `${sp.indent}${n++}.${sp.space}${sp.content}`;
          if (lines[i] !== exp) lines[i] = exp;
        } else {
          if (i >= subEnd) break;
          n = 1;
        }
      }
    }
    renumberOrderedRun(lines, idx + 1, newW, p.kind === "ol" ? nextNum + 1 : 1);
    return newPrefix;
  }
  function applyComposerTextEdit(input, form, newVal, cPos) {
    const oldVal = String(input.value || "");
    if (oldVal !== newVal) {
      let s = 0, oe = oldVal.length, ne = newVal.length;
      while (s < oe && s < ne && oldVal.charCodeAt(s) === newVal.charCodeAt(s)) s++;
      while (oe > s && ne > s && oldVal.charCodeAt(oe - 1) === newVal.charCodeAt(ne - 1)) { oe--; ne--; }
      const rep = newVal.slice(s, ne);
      let ok = false;
      try {
        input.setSelectionRange?.(s, oe);
        if (typeof document !== "undefined" && typeof document.execCommand === "function") ok = document.execCommand("insertText", false, rep) && input.value === newVal;
      } catch {}
      if (!ok) {
        try { if (typeof input.setRangeText === "function") { input.setRangeText(rep, s, oe, "end"); ok = input.value === newVal; } } catch {}
        if (!ok) input.value = newVal;
      }
    }
    const pos = Math.max(0, Math.min(cPos, String(input.value || "").length));
    try { if (typeof input.setSelectionRange === "function") input.setSelectionRange(pos, pos); else input.selectionStart = input.selectionEnd = pos; } catch {}
    form?._syncComposerUI?.();
  }
  function handleComposerSmartListKeydown(e, input, form) {
    if (!input || e.metaKey || e.ctrlKey || e.altKey) return false;
    const key = e.key;
    if (key !== "Enter" && key !== "Tab" && key !== "Backspace") return false;
    if (input.id === "super-input" && typeof roleMentionState !== "undefined" && roleMentionState?.open) return false;
    const val = String(input.value || "");
    const selS = typeof input.selectionStart === "number" ? input.selectionStart : val.length;
    const selE = typeof input.selectionEnd === "number" ? input.selectionEnd : selS;
    const lines = val.split("\n"), li = val.slice(0, selS).split("\n").length - 1, cur = lines[li] ?? "", p = parseMdListLine(cur);
    if (!p) return false;
    let ls = 0;
    for (let i = 0; i < li; i++) ls += lines[i].length + 1;
    const ci = selS - ls;

    if (key === "Enter") {
      const mod = typeof prefs?.sendKey === "function" && prefs.sendKey() === "mod";
      if ((mod ? e.shiftKey : !e.shiftKey) || ci < p.prefix.length) return false;
      e.preventDefault();
      if (selS === selE && !p.content.trim()) {
        if (p.indentWidth > 0) {
          const np = shiftMdListSubtree(lines, li, p, -1);
          applyComposerTextEdit(input, form, lines.join("\n"), ls + np.length);
        } else {
          lines[li] = "";
          renumberOrderedRun(lines, li + 1, 0, 1);
          applyComposerTextEdit(input, form, lines.join("\n"), ls);
        }
        return true;
      }
      const eli = val.slice(0, selE).split("\n").length - 1;
      let els = 0;
      for (let i = 0; i < eli; i++) els += lines[i].length + 1;
      const np = p.kind === "ol" ? `${p.indent}${p.num + 1}.${p.space}`
        : p.kind === "task" ? `${p.indent}${p.marker} [ ] ` : `${p.indent}${p.marker} `;
      lines.splice(li, eli - li + 1, cur.slice(0, ci), `${np}${(lines[eli] ?? "").slice(selE - els)}`);
      if (p.kind === "ol") renumberOrderedRun(lines, li + 2, p.indentWidth, p.num + 2);
      applyComposerTextEdit(input, form, lines.join("\n"), ls + ci + 1 + np.length);
      return true;
    }

    if (key === "Tab") {
      const delta = ci - p.prefix.length;
      if (e.shiftKey) {
        if (p.indentWidth === 0) return false;
        e.preventDefault();
        const np = shiftMdListSubtree(lines, li, p, -1);
        const ni = delta >= 0 ? np.length + delta : Math.min(np.length, Math.max(0, ci - (p.prefix.length - np.length)));
        applyComposerTextEdit(input, form, lines.join("\n"), ls + ni);
        return true;
      }
      let maxW = 0;
      for (let i = li - 1; i >= 0 && lines[i].trim(); i--) {
        const prev = parseMdListLine(lines[i]);
        if (prev) { maxW = prev.indentWidth + 4; break; }
        if (mdLineIndentWidth(lines[i]) === 0) break;
      }
      if (p.indentWidth + 4 > maxW) return false;
      e.preventDefault();
      const np = shiftMdListSubtree(lines, li, p, 1);
      const ni = delta >= 0 ? np.length + delta : Math.max(0, ci + (np.length - p.prefix.length));
      applyComposerTextEdit(input, form, lines.join("\n"), ls + ni);
      return true;
    }

    if (key === "Backspace" && !e.shiftKey && selS === selE && ci === p.prefix.length) {
      e.preventDefault();
      if (p.indentWidth > 0) {
        const np = shiftMdListSubtree(lines, li, p, -1);
        applyComposerTextEdit(input, form, lines.join("\n"), ls + np.length);
      } else {
        lines[li] = p.content;
        renumberOrderedRun(lines, li + 1, 0, 1);
        applyComposerTextEdit(input, form, lines.join("\n"), ls);
      }
      return true;
    }
    return false;
  }

  function bindComposer(form, input, send, machine) {
    if (machine) bindFiles(form, machine);
    const sendBtn = $(".send", form);
    sendBtn?.addEventListener("mousedown", (ev) => {
      if (sendBtn.classList.contains("is-stop")) ev.preventDefault();
    });
    sendBtn?.addEventListener("click", async (ev) => {
      if (!sendBtn.classList.contains("is-stop")) return;
      ev.preventDefault();
      ev.stopPropagation();
      if (form._interrupting) return;
      form._interrupting = true;
      syncComposerBtn(form);
      try { await doInterruptForm(form); }
      catch (err) { toast(err.message, "attn"); }
      finally { form._interrupting = false; syncComposerBtn(form); }
    });

    const submitNow = async () => {
      if (form._sending || input.disabled || input._composing) return;
      const hasFiles = Boolean(((form._files?.length || 0) + (form._links?.length || 0)) > 0);
      const rawShell = form.id === "composer" && Boolean(find(current) && !find(current).is_agent);
      const rawDraft = input.value;
      if (!rawDraft.trim() && !hasFiles && !rawShell) return;

      // Detach the submitted batch before the first await. New chips belong
      // to the next draft, even while uploads or the receipt are outstanding.
      form._sending = true;
      form._abortRequested = false;
      const files = form._files?.splice(0) || [];
      const links = form._links?.splice(0) || [];
      // Only the sidebar composer can switch conversations with a pending draft.
      const desiredM = files.length && input !== superInputEl ? machine?.() : undefined;
      input.value = "";
      const draft = input === superInputEl ? takeSuperDraft() : null;
      form._drawFiles?.();
      grow(input);
      syncComposerBtn(form);

      const preparing = form.id === "super-composer" && hasFiles ? $("#super-preparing") : null;
      if (preparing) preparing.hidden = false;
      try {
        const text = await withFiles(files, links, rawDraft, desiredM);
        const fileMachine = resolveUploadedFileMachine(files);
        if (preparing) preparing.hidden = true;
        await send(text, draft, { fileMachine });
        for (const f of files) {
          if (f.thumb) {
            if (typeof closeLightboxIfPendingUrl === "function") closeLightboxIfPendingUrl(f.thumb);
            try { URL.revokeObjectURL(f.thumb); } catch {}
            f.thumb = "";
          }
        }
        if (form._abortRequested && form.id === "x-composer" && extCur && !extCur.startsWith("h:")) {
          api(`/api/external/${encodeURIComponent(extCur)}/interrupt`, { body: {} }).catch(() => {});
        }
      } catch (err) {
        form._files?.unshift(...files);
        form._links?.unshift(...links);
        form._drawFiles?.();
        if (draft ? draftUntouched(draft) : !input.value) {
          input.value = rawDraft;
          if (draft) setReply(draft.re, { focus: false });
          grow(input);
        }
        toast(err.message, "attn");
      } finally {
        if (preparing) preparing.hidden = true;
        form._sending = false;
        syncComposerBtn(form);
        recheckPendingBuild?.();
      }
    };

    form._syncComposerUI = () => {
      grow(input);
      syncComposerBtn(form);
      if (input.id === "super-input") {
        if (typeof saveSuperDraft === "function") saveSuperDraft();
        if (typeof refreshRoleMentionPop === "function") refreshRoleMentionPop();
        if (typeof syncSuperRoleHighlight === "function") syncSuperRoleHighlight();
      }
    };
    if (input.id !== "super-input") {
      input.addEventListener("compositionstart", () => { input._composing = true; });
      input.addEventListener("compositionend", () => { input._composing = false; });
    }
    input.addEventListener("input", () => { grow(input); syncComposerBtn(form); });
    input.addEventListener("keydown", (e) => {
      if (e.defaultPrevented) return;
      if (input._composing || e.isComposing || e.keyCode === 229) return;
      if (handleComposerSmartListKeydown(e, input, form)) return;
      if (e.key !== "Enter" || e.shiftKey) return;
      const mod = e.metaKey || e.ctrlKey;
      // "mod": Enter makes a new line and ⌘/Ctrl+Enter sends.
      if (prefs.sendKey() === "mod" ? mod : !mod) {
        e.preventDefault();
        submitNow();
      }
    });
    form._submit = submitNow;
    form.addEventListener("submit", (e) => {
      e.preventDefault();
      submitNow();
    });
    syncComposerBtn(form);
  }

  bindComposer($("#composer"), $("#input"), async () => {
    throw new Error("旧窗口已停用，请从侧栏打开原生会话");
  }, () => (current || "").includes("@") ? current.slice(current.lastIndexOf("@") + 1) : "");

  // ───────────────────────────── rename dialog & session lifecycle actions
  const renameDlg = $("#rename-dlg");
  let renameSaveFn = null;
  function openRenameDialog({ title, label, hint, value, onSave }) {
    $("#rename-title").textContent = title || "重命名";
    $("#rename-label").textContent = label || "新名称";
    $("#rename-hint").textContent = hint || "";
    const inp = $("#rename-input");
    inp.value = value || "";
    renameSaveFn = onSave;
    renameDlg.showModal();
    setTimeout(() => { inp.focus(); inp.select(); }, 20);
  }
  $("#rename-form")?.addEventListener("submit", async (e) => {
    if (e.submitter?.value !== "ok") return;
    e.preventDefault();
    const val = $("#rename-input").value.trim();
    if (!val || !renameSaveFn) return;
    try {
      await renameSaveFn(val);
      renameDlg.close();
      recheckPendingBuild?.();
    } catch (err) { toast(err.message, "attn"); }
  });

  function resolveSessionTarget(token) {
    if (!token) {
      if (view === "pane" && current) token = "p:" + current;
      else if (view === "ext" && extCur) token = extCur.startsWith("h:") ? extCur : "x:" + extCur;
    }
    if (!token) return null;
    if (token.startsWith("p:")) {
      const pid = token.slice(2), v = find(pid);
      if (!v) return null;
      const meta = getSessMeta(v.kind, v.machine, v.session, "p:" + v.pane_id);
      return {
        token, type: "pane", pane_id: v.pane_id, workspace_id: v.workspace_id,
        kind: v.kind, machine: v.machine || "", session: v.session || "", cwd: v.cwd || "",
        title: title(v), name: v.name || "", pinned: !!meta?.pinned, archived: false, activeNow: view === "pane" && current === v.pane_id,
      };
    }
    if (token.startsWith("x:")) {
      const eid = token.slice(2), e = ext.find((x) => x.id === eid);
      if (!e) return null;
      const meta = getSessMeta(e.kind, e.machine, e.session, "x:" + e.id);
      return {
        token, type: "ext", ext_id: e.id,
        kind: e.kind, machine: e.machine || "", session: e.session || "", cwd: e.cwd || "",
        title: extName(e), name: "", pinned: !!meta?.pinned, archived: !!meta?.archived, live: !!e.live, activeNow: view === "ext" && extCur === e.id,
      };
    }
    if (token.startsWith("h:")) {
      const hid = token.slice(2), h = hist.find((x) => x.id === hid);
      if (!h) return null;
      const meta = getSessMeta(h.kind, h.machine, h.session, "h:" + h.id);
      return {
        token, type: "hist", hist_id: h.id,
        kind: h.kind, machine: h.machine || "", session: h.session || "", cwd: h.cwd || "",
        title: histName(h), name: h.name || "", pinned: !!meta?.pinned, archived: !!meta?.archived, activeNow: view === "ext" && extCur === "h:" + h.id,
      };
    }
    return null;
  }

  async function refreshSessionMeta() {
    try { await readSnapshot("state"); } catch {}
    renderSide();
    if (isPaneActive()) renderHead();
    if (isExtActive()) renderExtHead();
  }

  function promptRenameSession(target) {
    if (!target) return;
    openRenameDialog({
      title: "重命名会话",
      label: "会话标题",
      hint: "自定义标题在会话运行、归档与后续继续对话时都会保留。",
      value: target.title || "",
      onSave: async (newTitle) => {
        await api("/api/sessions/rename", { body: {
          pane_id: target.pane_id || "", workspace_id: target.workspace_id || "",
          ext_id: target.ext_id || "", hist_id: target.hist_id || "",
          kind: target.kind || "", machine: target.machine || "", session: target.session || "",
          title: newTitle,
        } });
        await refreshSessionMeta();
        toast("已重命名");
      },
    });
  }

  async function togglePinSession(target) {
    if (!target) return;
    const nextPin = !target.pinned;
    await api("/api/sessions/pin", { body: {
      key: target.token || "",
      pane_id: target.pane_id || "", ext_id: target.ext_id || "", hist_id: target.hist_id || "",
      kind: target.kind || "", machine: target.machine || "", session: target.session || "",
      pinned: nextPin,
    } });
    await refreshSessionMeta();
    toast(nextPin ? "已置顶到独立会话顶部" : "已取消置顶");
  }

  async function toggleArchiveSession(target) {
    if (!target) return;
    const nextArch = !target.archived;
    if (target.type === "pane" && nextArch && !confirm(`归档「${target.title}」？\n\n如果它正在运行，会先安全结束当前进程并移入侧边栏底部的「已归档」，随时可点击恢复对话。`)) return;
    await api("/api/sessions/archive", { body: {
      pane_id: target.pane_id || "", workspace_id: target.workspace_id || "",
      ext_id: target.ext_id || "", hist_id: target.hist_id || "",
      kind: target.kind || "", machine: target.machine || "", session: target.session || "",
      cwd: target.cwd || "", title: target.title || "", name: target.name || "",
      archived: nextArch,
    } });
    if (target.type === "pane" && nextArch) {
      await loadHistory(true);
      if (target.activeNow) location.hash = "#/collie";
    }
    await refreshSessionMeta();
    toast(nextArch ? "已归档到侧边栏底部" : "已移出归档");
  }

  async function removeSession(target) {
    if (!target) return;
    if (!confirm(`删除会话「${target.title}」？${target.type === "pane" ? "\n\n当前正在运行的会话将被关闭并从列表中移除。" : "\n\n该会话将从列表中移除。"}`)) return;
    await api("/api/sessions/delete", { body: {
      pane_id: target.pane_id || "", workspace_id: target.workspace_id || "",
      ext_id: target.ext_id || "", hist_id: target.hist_id || "",
      kind: target.kind || "", machine: target.machine || "", session: target.session || "",
    } });
    if (target.ext_id) { cancelList("ext"); ext = ext.filter((x) => x.id !== target.ext_id); }
    if (target.hist_id) { cancelList("hist"); hist = hist.filter((x) => x.id !== target.hist_id); histHash = ""; }
    await refreshSessionMeta();
    if (target.activeNow) location.hash = "#/collie";
    toast("已删除会话");
  }

  // Session-to-project assignment dialog
  const sessProjDlg = $("#sess-proj-dlg"), sessProjSel = $("#sess-proj-sel");
  let sessProjTarget = null;
  function openAssignSessionProject(target) {
    if (!target || !sessProjDlg) return;
    const mProjs = (state.projects || []).filter((p) => (p.machine || "") === (target.machine || ""));
    if (!mProjs.length) {
      toast(`${machineName(target.machine)} 还没有创建项目，可先点击左侧「新建项目」`);
      return;
    }
    sessProjTarget = target;
    $("#sess-proj-label").textContent = `将会话「${target.title}」归属到：`;
    const meta = getSessMeta(target.kind, target.machine, target.session, target.token);
    const curProj = projectOfSession(target.kind, target.machine, target.session, target.cwd, target.token);
    const curVal = meta?.project_id || curProj?.id || "-";
    sessProjSel.innerHTML = `<option value="-" data-sub="从项目分组中移出，显示在下方独立会话列表中" ${curVal === "-" ? "selected" : ""}>不归属项目（独立会话）</option>`
      + `<option value="" data-sub="根据工作目录自动归入匹配的项目" ${curVal === "" ? "selected" : ""}>自动按目录匹配</option>`
      + mProjs.map((p) => `<option value="${esc(p.id)}" data-sub="${esc(tilde(p.cwd))}" ${curVal === p.id ? "selected" : ""}>${esc(p.name)}</option>`).join("");
    enhance(sessProjSel);
    syncPick(sessProjSel);
    sessProjDlg.showModal();
  }
  $("#sess-proj-form")?.addEventListener("submit", async (e) => {
    if (e.submitter?.value !== "ok" || !sessProjTarget) return;
    e.preventDefault();
    const target = sessProjTarget;
    const pid = sessProjSel.value;
    try {
      await api("/api/sessions/project", { body: {
        key: target.token || "",
        pane_id: target.pane_id || "", ext_id: target.ext_id || "", hist_id: target.hist_id || "",
        kind: target.kind || "", machine: target.machine || "", session: target.session || "",
        project_id: pid,
      } });
      sessProjDlg.close();
      await refreshSessionMeta();
      toast(pid === "-" ? "已移出项目" : pid ? "已归属到项目" : "已恢复自动匹配");
    } catch (err) { toast(err.message, "attn"); }
  });

  async function removeProject(proj) {
    if (!proj) return;
    if (!confirm(`移除项目「${proj.name}」？\n\n仅从侧栏顶部移除该项目分组，项目目录下的文件与已有对话记录都会保留。`)) return;
    await api(`/api/projects/${encodeURIComponent(proj.id)}/delete`, { method: "POST", body: {} });
    await refreshSessionMeta();
    toast("已移除项目");
  }

  $("#btn-sync-projects")?.addEventListener("click", async (ev) => {
    const btn = ev.currentTarget;
    if (btn.classList.contains("spinning")) return;
    btn.classList.add("spinning");
    try {
      const r = await api("/api/projects/sync", { method: "POST", body: {} });
      await refreshSessionMeta();
      toast(r.added > 0 ? `已从宿主机同步 ${r.added} 个新项目` : "宿主机项目已是最新");
    } catch (err) {
      toast(err.message, "attn");
    } finally {
      btn.classList.remove("spinning");
    }
  });

  // Floating sidebar session & project context menus
  const sessPopMenu = $("#sess-pop-menu"), projPopMenu = $("#proj-pop-menu");
  let sessPopToken = null, sessPopBtn = null;
  let projPopId = null, projPopBtn = null;
  function closeSessPop() {
    if (sessPopMenu) sessPopMenu.hidden = true;
    sessPopBtn?.classList.remove("open");
    sessPopBtn = null; sessPopToken = null;
  }
  function closeProjPop() {
    if (projPopMenu) projPopMenu.hidden = true;
    projPopBtn?.classList.remove("open");
    projPopBtn = null; projPopId = null;
  }
  function closeSideMenus() { closeSessPop(); closeProjPop(); }

  document.addEventListener("click", (e) => {
    const openLaunchBtn = e.target.closest("[data-open-launch]");
    if (openLaunchBtn) {
      e.preventDefault();
      openLauncher();
      return;
    }
    const repoBtn = e.target.closest("[data-proj-repo]");
    if (repoBtn) {
      e.preventDefault(); e.stopPropagation();
      closeSideMenus();
      location.hash = "#/project/" + encodeURIComponent(repoBtn.dataset.projRepo);
      return;
    }
    const pb = e.target.closest("[data-pmenu]");
    if (pb) {
      e.preventDefault(); e.stopPropagation();
      $$(".menu").forEach((m) => { if (m !== projPopMenu) m.hidden = true; });
      closeSessPop();
      if (projPopBtn === pb && !projPopMenu.hidden) { closeProjPop(); return; }
      closeProjPop();
      projPopId = pb.dataset.pmenu;
      projPopBtn = pb; pb.classList.add("open");
      projPopMenu.hidden = false;
      const r = pb.getBoundingClientRect();
      projPopMenu.style.left = Math.min(innerWidth - 172, Math.max(8, r.right - 144)) + "px";
      projPopMenu.style.top = (r.bottom + 130 > innerHeight ? Math.max(8, r.top - 120) : r.bottom + 4) + "px";
      return;
    }
    const pact = e.target.closest("#proj-pop-menu [data-pact]")?.dataset.pact;
    if (pact) {
      const proj = (state.projects || []).find((p) => p.id === projPopId);
      closeProjPop();
      if (proj) {
        if (pact === "repo") location.hash = "#/project/" + encodeURIComponent(proj.id);
        if (pact === "edit") openLauncher(proj);
        if (pact === "delete") removeProject(proj).catch((err) => toast(err.message, "attn"));
      }
      return;
    }
    const projToggle = e.target.closest("[data-proj-toggle]");
    if (projToggle && !e.target.closest("button")) {
      const pid = projToggle.dataset.projToggle;
      const node = projToggle.closest(".proj-node");
      const nextOpen = !node?.classList.contains("open");
      setProjOpen(pid, nextOpen);
      renderSessions();
      if (nextOpen) resumeSideSelection(projectScope(pid));
      return;
    }
    const spBtn = e.target.closest("[data-spin]");
    if (spBtn) {
      e.preventDefault(); e.stopPropagation();
      const target = resolveSessionTarget(spBtn.dataset.spin);
      if (target) togglePinSession(target).catch((err) => toast(err.message, "attn"));
      return;
    }
    const mb = e.target.closest("[data-smenu]");
    if (mb) {
      e.preventDefault(); e.stopPropagation();
      $$(".menu").forEach((m) => { if (m !== sessPopMenu) m.hidden = true; });
      closeProjPop();
      if (sessPopBtn === mb && !sessPopMenu.hidden) { closeSessPop(); return; }
      closeSessPop();
      const target = resolveSessionTarget(mb.dataset.smenu);
      if (!target) return;
      sessPopToken = mb.dataset.smenu;
      sessPopBtn = mb; mb.classList.add("open");
      $("#spm-archive").textContent = target.archived ? "移出归档" : "归档会话";
      const curP = projectOfSession(target.kind, target.machine, target.session, target.cwd, target.token);
      const spmPin = $("#spm-pin");
      if (spmPin) {
        spmPin.hidden = Boolean(curP || target.archived);
        spmPin.textContent = target.pinned ? "取消置顶" : "置顶会话";
      }
      const spmProj = $("#spm-project");
      if (spmProj) {
        spmProj.textContent = curP ? "更改 / 移出项目…" : "归属到项目…";
      }
      sessPopMenu.hidden = false;
      const r = mb.getBoundingClientRect();
      const left = Math.min(innerWidth - 176, Math.max(8, r.right - 148));
      const top = r.bottom + 195 > innerHeight ? Math.max(8, r.top - 180) : r.bottom + 4;
      sessPopMenu.style.left = left + "px";
      sessPopMenu.style.top = top + "px";
      return;
    }
    const sact = e.target.closest("#sess-pop-menu [data-sact]")?.dataset.sact;
    if (sact) {
      const target = resolveSessionTarget(sessPopToken);
      closeSessPop();
      if (sact === "pin") togglePinSession(target).catch((err) => toast(err.message, "attn"));
      if (sact === "rename") promptRenameSession(target);
      if (sact === "project") openAssignSessionProject(target);
      if (sact === "archive") toggleArchiveSession(target).catch((err) => toast(err.message, "attn"));
      if (sact === "delete") removeSession(target).catch((err) => toast(err.message, "attn"));
      return;
    }
    closeSideMenus();
    const opener = e.target.closest("[data-menu]");
    $$(".menu:not(#sess-pop-menu):not(#proj-pop-menu)").forEach((m) => { if (!opener || m.id !== opener.dataset.menu) m.hidden = true; });
    if (opener) { const m = $("#" + opener.dataset.menu); m.hidden = !m.hidden; }
  });
  $(".side-scroll")?.addEventListener("scroll", closeSideMenus, { passive: true });

  document.addEventListener("click", async (e) => {
    const act = e.target.closest("[data-act]")?.dataset.act;
    if (!act) return;
    try {
      if (act === "interrupt") {
        if (!current) return;
        await api(paneURL(current, "interrupt"), { body: {} });
        toast("已中止当前任务");
      }
      if (act === "interrupt-ext") {
        if (!extCur || extCur.startsWith("h:")) return;
        await api(`/api/external/${encodeURIComponent(extCur)}/interrupt`, { body: {} });
        const cur = ext.find((x) => x.id === extCur);
        if (cur) { cur.status = "idle"; cur.live = false; renderExt(); renderExtHead(); }
        toast("已中止当前任务");
        setTimeout(() => loadExternal().catch(() => {}), 800);
      }
      if (act === "interrupt-router") {
        await api("/api/super/router/interrupt", { body: {} });
        toast("已中止 Collie 当前处理");
      }
      if (act === "sess-rename") promptRenameSession(resolveSessionTarget());
      if (act === "sess-project") openAssignSessionProject(resolveSessionTarget());
      if (act === "sess-archive") await toggleArchiveSession(resolveSessionTarget());
      if (act === "sess-delete") await removeSession(resolveSessionTarget());
      if (act === "router-cfg") {
        if (view !== "collie") location.hash = "#/collie";
        toggleRouterPop(true);
      }
      if (act === "router-restart") {
        if (!confirm("重启 Collie？它会读自己的记忆恢复上下文，排队的消息不会丢。")) return;
        await api("/api/super/router/restart", { method: "POST", body: {} });
        toast("Collie 正在重启");
      }
      if (act === "pause") {
        const cur = (await api("/api/super/settings")).settings;
        await api("/api/super/settings", { body: { settings: { ...cur, paused: !cur.paused } } });
        toast(cur.paused ? "已恢复投递" : "已暂停投递");
      }
      if (act === "trace" || act === "eval") location.hash = "#/eval";
      if (act === "settings") { settingsTab = "collie"; store.set("settingsTab", "collie"); location.hash = "#/settings"; if (view === "settings") openPanel("settings"); }
    } catch (err) { toast(err.message, "attn"); }
  });

  // Project editor and directory picker
  const DEFAULT_PROJECT_NAME = "新项目";
  const sheet = $("#launch");
  const cwdInput = $("#l-cwd");
  const projNameInput = $("#l-proj-name");
  const dirPickerDlg = $("#dir-picker-dlg");
  const dirPickBtn = $("#dir-pick-btn");
  const dirBrowseBtn = $("#dir-browse-btn");
  let projNameTouched = false;
  let editingProj = null;
  let dirPickerPath = "~";
  let dirPickBusy = false;

  function selectedMachineHome() {
    const m = (state.machines || []).find((x) => x.id === pickMachine);
    return m?.home || treeMetaByMachine.get(pickMachine)?.home || "";
  }
  function isGenericRootPath(p) {
    const s = cleanPath(p || "").trim().replace(/[\\/]+$/, "");
    if (!s || s === "~" || s === "/" || s === "\\") return true;
    if (/^[A-Za-z]:$/.test(s)) return true;
    const mHome = selectedMachineHome();
    if (mHome) {
      const hm = cleanPath(mHome).trim().replace(/[\\/]+$/, "");
      if (hm && s.replace(/\//g, "\\").toLowerCase() === hm.replace(/\//g, "\\").toLowerCase()) return true;
      if (tilde(s, mHome) === "~") return true;
    }
    return false;
  }
  function suggestProjectNameFromCwd(p) {
    if (editingProj) return;
    if (projNameTouched && projNameInput.value.trim()) return;
    if (isGenericRootPath(p)) {
      if (!projNameTouched) projNameInput.value = DEFAULT_PROJECT_NAME;
      return;
    }
    const s = cleanPath(p || "").trim().replace(/[\\/]+$/, "");
    const leaf = s.split(/[\\/]/).pop() || "";
    projNameInput.value = leaf || DEFAULT_PROJECT_NAME;
  }
  function applySelectedDir(nextPath) {
    const val = String(nextPath || "").trim() || "~";
    cwdInput.value = val;
    $("#launch-error").textContent = "";
    suggestProjectNameFromCwd(val);
  }
  function syncDirPickerMode() {
    const useNative = canPickLocalDir(pickMachine);
    if (dirBrowseBtn) dirBrowseBtn.hidden = !useNative;
    if (dirPickBtn) {
      dirPickBtn.title = useNative ? "打开本机系统文件夹选择框" : "浏览并选择目标电脑上的目录";
    }
  }
  document.addEventListener("collie:localhost", syncDirPickerMode);

  let launchSeq = 0;
  async function fillLaunchModels(presetModel, presetEffort) {
    const seq = ++launchSeq, kind = $("input[name=kind]:checked")?.value;
    const mSel = $("#l-model");
    const keep = { model: mSel.value, effort: $("#l-effort").value, key: mSel._key };
    const info = await modelsFor(kind, pickMachine);
    if (seq !== launchSeq) return;
    const same = presetModel === undefined && keep.key === kind + "@" + pickMachine;
    const mem = getSavedModel(kind, pickMachine);
    mSel._key = kind + "@" + pickMachine;
    const list = [...(info.models || [])];
    const { model: wantModel, effort: wantEffort } = modelChoice(info,
      presetModel !== undefined ? presetModel : same ? keep.model : (mem?.model || ""),
      presetEffort !== undefined ? presetEffort : same ? keep.effort : (mem?.effort || ""));
    mSel._modelInfo = info;
    if (wantModel && !list.some((m) => m.id === wantModel)) list.unshift({ id: wantModel });
    const def = info.default ? info.default.split("/").pop() : "";
    mSel.innerHTML = `<option value="" data-short="默认模型" data-sub="${esc(info.default ? "现在是 " + info.default : "agent 自己的设置")}">默认${def ? "（" + esc(def) + "）" : ""}</option>` +
      list.map((m) => `<option value="${esc(m.id)}" data-sub="${esc(m.label && m.label !== m.id ? m.id : "")}">${esc(m.label || m.id)}</option>`).join("");
    mSel.value = wantModel && list.some((m) => m.id === wantModel) ? wantModel : "";
    fillLaunchEfforts(info, wantEffort);
    syncPick(mSel);
  }
  function fillLaunchEfforts(info, want) {
    const eSel = $("#l-effort");
    const effs = effortsFor(info, $("#l-model").value);
    const defE = effs.includes(info.default_effort) ? info.default_effort : "";
    eSel.innerHTML = `<option value="" data-short="思考 · ${esc(EFFORT_LABEL[defE] || defE || "默认")}">默认（${esc(EFFORT_LABEL[defE] || defE || "agent 自己定")}）</option>` +
      effs.map((e) => `<option value="${esc(e)}" data-short="思考 · ${esc(EFFORT_LABEL[e] || e)}">${esc(EFFORT_LABEL[e] || e)}</option>`).join("");
    eSel.value = effs.includes(want) ? want : "";
    eSel.hidden = effs.length === 0;
    $("#l-model-row")?.classList?.toggle("is-single", effs.length === 0);
    syncPick(eSel);
  }
  $("#l-model").addEventListener("change", () => {
    const kind = $("input[name=kind]:checked").value;
    fillLaunchEfforts($("#l-model")._modelInfo || {}, $("#l-effort").value);
    saveLastModel(kind, pickMachine, $("#l-model").value, $("#l-effort").value);
  });
  $("#l-effort").addEventListener("change", () => {
    const kind = $("input[name=kind]:checked").value;
    saveLastModel(kind, pickMachine, $("#l-model").value, $("#l-effort").value);
  });

  let pickMachine = "";
  const recentKey = () => "recentDirs" + (pickMachine ? ":" + pickMachine : "");
  function renderMachinePick(silent = false) {
    const ms = runnableMachines(pickMachine);
    $("#l-machine-field").hidden = ms.length < 2;
    if (!ms.some((m) => m.id === pickMachine)) pickMachine = ms[0]?.id || "";
    $("#l-machines").innerHTML = ms.map((m) => `<button type="button" class="${m.id === pickMachine ? "on" : ""}" data-m="${esc(m.id)}">
      ${osGlyph(m.os)}${esc(m.name)}${m.local ? "<small>hub</small>" : ""}</button>`).join("");
    markKinds(silent);
    syncDirPickerMode();
  }
  function markKinds(silent = false) {
    const have = (state.machines || []).find((m) => m.id === pickMachine)?.agents;
    for (const r of $$("input[name=kind]")) {
      const k = r.value === "antigravity" ? "agy" : r.value;
      const card = r.closest(".kind-card"), small = card.querySelector("small");
      small.dataset.cmd ||= small.textContent;
      const missing = Array.isArray(have) && k in AGENT_LABEL && !have.includes(k);
      r.disabled = missing;
      card.classList.toggle("missing", missing);
      card.title = missing ? "这台电脑上没装 " + AGENT_LABEL[k] : "";
      small.textContent = missing ? "未安装" : small.dataset.cmd;
    }
    if ($("input[name=kind]:checked")?.disabled) {
      const first = $$("input[name=kind]").find((r) => !r.disabled);
      if (first) {
        first.checked = true;
        if (!silent) first.dispatchEvent(new Event("change"));
      }
    }
  }

  // ── Multi-level Expandable Directory Tree inside secondary <dialog id="dir-picker-dlg"> ──
  const treeCache = new Map();         // "machine::normKey" -> { path, display, parent, home, sep, drives, dirs }
  const treeMetaByMachine = new Map(); // machine -> { home, sep, drives }
  const treeInFlight = new Map();      // "machine::normKey" -> Promise
  const treeExpanded = new Set();      // set of normKeys currently expanded
  const treeLoading = new Set();
  let treeMeta = { home: "", sep: "/", drives: [] };
  let treeRoot = "~";                  // active top root path ("~", "/", or "C:\\", "D:\\")
  let treeReqSeq = 0;
  let crumbsScrollRaf = 0;
  let dirTreeMachine = "";
  let dirPickerOnConfirm = null;

  function activeDirMachine() {
    return dirTreeMachine !== "" || dirPickerDlg?.open ? dirTreeMachine : pickMachine;
  }

  function clearDirTreeCache(machineId = null) {
    treeExpanded.clear();
    treeLoading.clear();
    if (machineId === null || machineId === undefined) {
      treeCache.clear();
      treeInFlight.clear();
      treeMetaByMachine.clear();
      treeMeta = { home: "", sep: "/", drives: [] };
      return;
    }
    const keyPrefix = String(machineId || "") + "::";
    for (const k of [...treeCache.keys()]) {
      if (k.startsWith(keyPrefix)) treeCache.delete(k);
    }
    for (const k of [...treeInFlight.keys()]) {
      if (k.startsWith(keyPrefix)) treeInFlight.delete(k);
    }
    treeMetaByMachine.delete(String(machineId || ""));
    if (activeDirMachine() === String(machineId || "")) {
      treeMeta = { home: "", sep: "/", drives: [] };
    }
  }

  function treeNormKey(p) {
    let s = cleanPath(p || "").trim();
    if (!s || s === "~") return "~";
    const sep = treeMeta.sep || (s.includes("\\") || /^[A-Za-z]:/.test(s) ? "\\" : "/");
    if (treeMeta.home) {
      const hm = cleanPath(treeMeta.home).replace(/\\/g, "/").replace(/\/+$/, "");
      const sn = s.replace(/\\/g, "/");
      if (sn.toLowerCase() === hm.toLowerCase()) return "~";
      if (sn.toLowerCase().startsWith(hm.toLowerCase() + "/")) {
        s = "~/" + sn.slice(hm.length + 1);
      }
    }
    s = s.replace(/\\/g, "/");
    if (/^[A-Za-z]:$/.test(s)) s += "/";
    if (s.length > 1 && !/^[A-Za-z]:\/$/.test(s)) s = s.replace(/\/+$/, "");
    void sep;
    return treeMeta.drives?.length || /^[A-Za-z]:/.test(s) ? s.toLowerCase() : s;
  }

  function joinChildPath(parentPath, childName) {
    if (/^[A-Za-z]:[\\/]?$/.test(childName)) {
      return childName.replace(/\//g, "\\").replace(/\\?$/, "\\");
    }
    const isWin = Boolean(treeMeta.drives?.length) || parentPath.includes("\\") || /^[A-Za-z]:/.test(parentPath);
    const sep = isWin && !parentPath.startsWith("~") ? "\\" : "/";
    const baseP = parentPath.replace(/[\\/]+$/, "");
    if (!baseP || baseP === "/") return "/" + childName;
    if (/^[A-Za-z]:$/.test(baseP)) return baseP + "\\" + childName;
    return baseP + sep + childName;
  }

  async function fetchDirNode(p, force = false) {
    const raw = (p || "~").trim() || "~";
    const machine = dirTreeMachine;
    const prelimKey = machine + "::" + treeNormKey(raw);
    if (!force && treeCache.has(prelimKey)) return treeCache.get(prelimKey);
    if (!force && treeInFlight.has(prelimKey)) return treeInFlight.get(prelimKey);
    const req = (async () => {
      const r = await api("/api/dirs?path=" + encodeURIComponent(raw) + (machine ? "&machine=" + encodeURIComponent(machine) : ""));
      const meta = treeMetaByMachine.get(machine) || { home: "", sep: "/", drives: [] };
      if (r.home) meta.home = r.home;
      if (r.sep) meta.sep = r.sep;
      if (Array.isArray(r.drives)) meta.drives = r.drives;
      treeMetaByMachine.set(machine, meta);
      if (machine === dirTreeMachine) treeMeta = meta;
      const canonical = r.display && r.display.startsWith("~") ? r.display.replace(/\\/g, "/") : r.path;
      const nk = treeNormKey(canonical);
      const entry = { ...r, canonical, nk };
      treeCache.set(machine + "::" + nk, entry);
      treeCache.set(prelimKey, entry);
      return entry;
    })();
    treeInFlight.set(prelimKey, req);
    try { return await req; }
    finally { if (treeInFlight.get(prelimKey) === req) treeInFlight.delete(prelimKey); }
  }

  function inferRootAndChain(targetPath) {
    const s = cleanPath(targetPath || "~").trim() || "~";
    const norm = s.replace(/\\/g, "/");
    if (treeMeta.home) {
      const hm = cleanPath(treeMeta.home).replace(/\\/g, "/").replace(/\/+$/, "");
      if (norm === "~" || norm.startsWith("~/") || norm.toLowerCase() === hm.toLowerCase() || norm.toLowerCase().startsWith(hm.toLowerCase() + "/")) {
        const rel = (norm === "~" || norm.toLowerCase() === hm.toLowerCase())
          ? ""
          : norm.startsWith("~/") ? norm.slice(2) : norm.slice(hm.length + 1);
        const parts = rel.split("/").filter(Boolean);
        const chain = ["~"];
        let acc = "~";
        for (const pt of parts) { acc += "/" + pt; chain.push(acc); }
        return { root: "~", chain };
      }
    } else if (norm === "~" || norm.startsWith("~/")) {
      const parts = norm.slice(2).split("/").filter(Boolean);
      const chain = ["~"];
      let acc = "~";
      for (const pt of parts) { acc += "/" + pt; chain.push(acc); }
      return { root: "~", chain };
    }
    if (/^[A-Za-z]:/.test(norm)) {
      const drv = norm.slice(0, 2).toUpperCase() + "\\";
      const rest = norm.slice(2).replace(/^\/+/, "");
      const parts = rest ? rest.split("/").filter(Boolean) : [];
      const chain = [drv];
      let acc = drv.slice(0, 2);
      for (const pt of parts) { acc += "\\" + pt; chain.push(acc); }
      return { root: drv, chain };
    }
    const parts = norm.replace(/^\/+/, "").split("/").filter(Boolean);
    const chain = ["/"];
    let acc = "";
    for (const pt of parts) { acc += "/" + pt; chain.push(acc); }
    return { root: "/", chain };
  }

  function syncDirPickerSelected() {
    const selEl = $("#dp-selected");
    if (!selEl) return;
    selEl.textContent = dirPickerPath;
    selEl.title = dirPickerPath;
  }

  function renderDirToolbar() {
    const rootsEl = $("#dir-roots");
    const crumbsEl = $("#dir-crumbs");
    const curKey = treeNormKey(dirPickerPath);
    const roots = [{ label: "主目录 ~", path: "~" }];
    if (treeMeta.drives?.length) {
      for (const d of treeMeta.drives) roots.push({ label: d.replace(/\\$/, ""), path: d });
    } else {
      roots.push({ label: "根目录 /", path: "/" });
    }
    if (rootsEl) {
      rootsEl.innerHTML = roots.map((rt) => {
        const on = treeNormKey(treeRoot) === treeNormKey(rt.path);
        return `<button type="button" class="dir-root-btn ${on ? "on" : ""}" data-root="${esc(rt.path)}">${esc(rt.label)}</button>`;
      }).join("");
    }
    const { chain } = inferRootAndChain(dirPickerPath);
    if (crumbsEl) {
      crumbsEl.innerHTML = chain.map((cp, idx) => {
        const label = idx === 0 ? (cp === "~" ? "~" : cp.replace(/\\$/, "")) : cp.replace(/[\\/]+$/, "").split(/[\\/]/).pop();
        const isCur = idx === chain.length - 1;
        return `${idx ? '<span class="dt-sep">›</span>' : ""}<button type="button" class="dt-crumb ${isCur ? "cur" : ""}" data-crumb="${esc(cp)}">${esc(label)}</button>`;
      }).join("");
      if (!crumbsScrollRaf) {
        crumbsScrollRaf = requestAnimationFrame(() => {
          crumbsScrollRaf = 0;
          if (crumbsEl) crumbsEl.scrollLeft = crumbsEl.scrollWidth;
        });
      }
    }
    const upBtn = $("#dir-up");
    if (upBtn) {
      const atTop = curKey === "/" || (curKey === "~" && !treeMeta.home);
      upBtn.disabled = atTop;
    }
    syncDirPickerSelected();
  }

  function renderDirTreeDOM() {
    renderDirToolbar();
    const box = $("#dir-tree");
    if (!box) return;
    const selKey = treeNormKey(dirPickerPath);

    const renderBranch = (nodePath, label, isRoot = false, depth = 0) => {
      if (depth > 18) return "";
      const nk = treeNormKey(nodePath);
      const cached = treeCache.get(dirTreeMachine + "::" + nk);
      const expanded = treeExpanded.has(nk);
      const selected = nk === selKey;
      const loading = treeLoading.has(nk);
      const knownEmpty = Boolean(cached && Array.isArray(cached.dirs) && cached.dirs.length === 0);
      const chevCls = knownEmpty && !isRoot ? "leaf" : expanded ? "open" : "";
      let kidsHTML = "";
      if (expanded) {
        if (loading && !cached) {
          kidsHTML = `<div class="dt-empty">加载中…</div>`;
        } else if (cached) {
          if (cached.dirs.length) {
            kidsHTML = `<ul class="dt-ul nested">${cached.dirs.map((d) => renderBranch(joinChildPath(cached.canonical || nodePath, d), d, false, depth + 1)).join("")}</ul>`;
          } else {
            kidsHTML = `<div class="dt-empty">没有子文件夹</div>`;
          }
        }
      }
      return `<li class="dt-li">
        <div class="dt-row ${selected ? "selected" : ""}" data-dt-path="${esc(cached?.canonical || nodePath)}">
          <button type="button" class="dt-chev ${chevCls}" data-dt-toggle="${esc(cached?.canonical || nodePath)}" tabindex="-1" aria-label="展开或收起">${CHEV_RIGHT_ICO}</button>
          <span class="dt-ico">${expanded || selected ? GLYPHS.folderOpen : GLYPHS.folder}</span>
          <span class="dt-label">${esc(label)}</span>
          ${selected ? '<span class="dt-badge">当前</span>' : ""}
        </div>
        ${kidsHTML}
      </li>`;
    };

    const rootLabel = treeRoot === "~" ? `~ (${tilde(treeMeta.home || "~") === "~" && treeMeta.home ? cleanPath(treeMeta.home) : "主目录"})` : treeRoot;
    box.innerHTML = `<ul class="dt-ul">${renderBranch(treeRoot, rootLabel, true, 0)}</ul>`;
  }

  async function navigateTreeTo(targetPath, { scrollIntoView = true } = {}) {
    const seq = ++treeReqSeq;
    const raw = (targetPath || "~").trim() || "~";
    const prelim = inferRootAndChain(raw);
    treeRoot = prelim.root;
    dirPickerPath = raw;
    for (const step of prelim.chain) treeExpanded.add(treeNormKey(step));
    const rootKey = dirTreeMachine + "::" + treeNormKey("~");
    const rawKey = dirTreeMachine + "::" + treeNormKey(raw);
    const needInit = !treeCache.has(rootKey) || !treeCache.has(rawKey);
    if (needInit) {
      treeLoading.add(treeNormKey(prelim.root));
      renderDirTreeDOM();
    }
    try {
      const [, node] = raw === "~"
        ? [null, await fetchDirNode("~")]
        : await Promise.all([fetchDirNode("~"), fetchDirNode(raw)]);
      treeLoading.delete(treeNormKey(prelim.root));
      if (seq !== treeReqSeq) return;
      const disp = node.display && node.display.startsWith("~") ? node.display : node.path;
      dirPickerPath = disp;
      const { root, chain } = inferRootAndChain(disp);
      treeRoot = root;
      const uncachedSteps = [];
      for (const step of chain) {
        const snk = treeNormKey(step);
        treeExpanded.add(snk);
        if (!treeCache.has(dirTreeMachine + "::" + snk)) uncachedSteps.push(step);
      }
      if (uncachedSteps.length) {
        await Promise.all(uncachedSteps.map((step) => fetchDirNode(step).catch(() => {})));
        if (seq !== treeReqSeq) return;
      }
      renderDirTreeDOM();
      if (scrollIntoView) {
        requestAnimationFrame(() => {
          $("#dir-tree .dt-row.selected")?.scrollIntoView({ block: "nearest" });
        });
      }
    } catch (err) {
      treeLoading.delete(treeNormKey(prelim.root));
      if (seq !== treeReqSeq) return;
      renderDirTreeDOM();
      $("#dir-picker-error").textContent = "读取目录失败：" + err.message;
    }
  }

  function renderRecentDirs() {
    const recent = store.get(recentKey(), []);
    const chips = (Array.isArray(recent) ? recent : []).filter(Boolean).slice(0, 3).map((d) => ({
      label: tilde(d, selectedMachineHome()) || d,
      path: d,
    }));
    const recEl = $("#recent");
    if (!recEl) return;
    recEl.hidden = chips.length === 0;
    recEl.innerHTML = chips.length
      ? chips.map((c) => `<button type="button" class="launch-rec-chip" data-d="${esc(c.path)}" title="${esc(c.path)}">${esc(c.label)}</button>`).join("")
      : "";
  }

  function openDirPickerDialog(initialPath, opts = {}) {
    if (!dirPickerDlg) return;
    dirTreeMachine = opts && opts.machine !== undefined ? String(opts.machine || "") : pickMachine;
    dirPickerOnConfirm = opts && typeof opts.onConfirm === "function" ? opts.onConfirm : null;
    treeMeta = treeMetaByMachine.get(dirTreeMachine) || { home: "", sep: "/", drives: [] };
    treeExpanded.clear();
    treeLoading.clear();
    $("#dir-mkdir-row").hidden = true;
    $("#dir-picker-error").textContent = "";
    const mp = $("#dp-machine-pill");
    if (mp) {
      const showPill = Boolean(opts?.alwaysShowMachine) || runnableMachines(dirTreeMachine).length > 1;
      mp.hidden = !showPill;
      if (showPill) mp.textContent = machineName(dirTreeMachine);
    }
    dirPickerPath = String(initialPath || (dirPickerOnConfirm ? "~" : cwdInput?.value) || "~").trim() || "~";
    syncDirPickerSelected();
    if (!dirPickerDlg.open) dirPickerDlg.showModal();
    navigateTreeTo(dirPickerPath);
  }

  async function pickDirectoryForMachine(machineId, initialPath = "~", { preferNative = true, onPicked } = {}) {
    const mId = String(machineId || "");
    const startPath = String(initialPath || "~").trim() || "~";
    if (!preferNative || !canPickLocalDir(mId)) {
      openDirPickerDialog(startPath, { machine: mId, alwaysShowMachine: true, onConfirm: onPicked });
      return;
    }
    try {
      const res = await pickLocalDir(startPath);
      if (!res.cancelled && res.path) {
        onPicked?.(res.path);
      }
    } catch (err) {
      if (err?.status === 409 || err?.status === 401) {
        toast(err.message || "打开系统目录选择框失败", "attn");
      } else {
        toast("系统目录框暂不可用，已切换为站内浏览");
        openDirPickerDialog(startPath, { machine: mId, alwaysShowMachine: true, onConfirm: onPicked });
      }
    }
  }

  $("#dir-roots")?.addEventListener("click", (e) => {
    const b = e.target.closest("[data-root]");
    if (!b) return;
    $("#dir-picker-error").textContent = "";
    treeRoot = b.dataset.root;
    navigateTreeTo(b.dataset.root);
  });
  $("#dir-crumbs")?.addEventListener("click", (e) => {
    const b = e.target.closest("[data-crumb]");
    if (!b) return;
    $("#dir-picker-error").textContent = "";
    navigateTreeTo(b.dataset.crumb);
  });
  $("#dir-tree")?.addEventListener("click", async (e) => {
    const tog = e.target.closest("[data-dt-toggle]");
    if (tog) {
      e.stopPropagation();
      const p = tog.dataset.dtToggle, nk = treeNormKey(p);
      if (treeExpanded.has(nk)) {
        treeExpanded.delete(nk);
        renderDirTreeDOM();
      } else if (treeCache.has(dirTreeMachine + "::" + nk)) {
        treeExpanded.add(nk);
        renderDirTreeDOM();
      } else {
        treeExpanded.add(nk);
        treeLoading.add(nk);
        renderDirTreeDOM();
        await fetchDirNode(p).catch(() => {});
        treeLoading.delete(nk);
        renderDirTreeDOM();
      }
      return;
    }
    const row = e.target.closest("[data-dt-path]");
    if (!row) return;
    $("#dir-picker-error").textContent = "";
    const p = row.dataset.dtPath, nk = treeNormKey(p);
    dirPickerPath = p;
    if (!treeExpanded.has(nk)) {
      treeExpanded.add(nk);
      if (!treeCache.has(dirTreeMachine + "::" + nk)) {
        treeLoading.add(nk);
        renderDirTreeDOM();
        await fetchDirNode(p).catch(() => {});
        treeLoading.delete(nk);
      }
    }
    renderDirTreeDOM();
  });

  $("#dir-up")?.addEventListener("click", () => {
    $("#dir-picker-error").textContent = "";
    const curNk = treeNormKey(dirPickerPath);
    const cached = treeCache.get(dirTreeMachine + "::" + curNk);
    let up = cached?.parent || "";
    if (!up || up === "/") {
      const v = dirPickerPath.replace(/[\\/]+$/, "");
      if (/^[A-Za-z]:$/.test(v)) {
        if (treeMeta.drives?.length > 1) return;
        up = v + "\\";
      } else {
        const i = Math.max(v.lastIndexOf("/"), v.lastIndexOf("\\"));
        up = i > 0 ? v.slice(0, i) : i === 0 ? "/" : "~";
        if (/^[A-Za-z]:$/.test(up)) up += "\\";
      }
    }
    navigateTreeTo(up);
  });

  $("#dir-mkdir-btn")?.addEventListener("click", () => {
    const row = $("#dir-mkdir-row"), inp = $("#dir-mkdir-input");
    row.hidden = !row.hidden;
    if (!row.hidden) { inp.value = ""; inp.focus(); }
  });
  $("#dir-mkdir-cancel")?.addEventListener("click", () => { $("#dir-mkdir-row").hidden = true; });
  async function submitMkdir() {
    const inp = $("#dir-mkdir-input"), name = inp.value.trim();
    if (!name) return;
    $("#dir-picker-error").textContent = "";
    const parent = dirPickerPath.trim() || "~";
    try {
      const r = await api("/api/dirs" + (dirTreeMachine ? "?machine=" + encodeURIComponent(dirTreeMachine) : ""), { body: { parent, name } });
      $("#dir-mkdir-row").hidden = true;
      inp.value = "";
      await fetchDirNode(parent, true);
      const nextP = r.display && r.display.startsWith("~") ? r.display : r.path;
      await navigateTreeTo(nextP);
      toast(`已创建文件夹「${name}」`);
    } catch (err) { $("#dir-picker-error").textContent = err.message; }
  }
  $("#dir-mkdir-ok")?.addEventListener("click", submitMkdir);
  $("#dir-mkdir-input")?.addEventListener("keydown", (e) => {
    if (e.key === "Enter") { e.preventDefault(); submitMkdir(); }
  });

  $("#dir-picker-confirm")?.addEventListener("click", () => {
    const picked = dirPickerPath;
    const cb = dirPickerOnConfirm;
    dirPickerOnConfirm = null;
    dirPickerDlg?.close();
    if (cb) cb(picked);
    else applySelectedDir(picked);
  });
  $("#dir-picker-close")?.addEventListener("click", () => {
    dirPickerOnConfirm = null;
    dirPickerDlg?.close();
  });
  $("#dir-picker-cancel")?.addEventListener("click", () => {
    dirPickerOnConfirm = null;
    dirPickerDlg?.close();
  });
  dirPickerDlg?.addEventListener("click", (e) => {
    if (e.target === dirPickerDlg) {
      dirPickerOnConfirm = null;
      dirPickerDlg.close();
    }
  });
  dirPickerDlg?.addEventListener("close", () => {
    dirPickerOnConfirm = null;
  });

  dirBrowseBtn?.addEventListener("click", () => openDirPickerDialog(cwdInput.value));
  dirPickBtn?.addEventListener("click", async () => {
    if (dirPickBusy) return;
    if (!canPickLocalDir(pickMachine)) {
      openDirPickerDialog(cwdInput.value);
      return;
    }
    dirPickBusy = true;
    const labelSpan = dirPickBtn.querySelector?.("span");
    const prevLabel = labelSpan ? labelSpan.textContent : "";
    dirPickBtn.disabled = true;
    dirPickBtn.classList?.add("busy");
    if (labelSpan) labelSpan.textContent = "选择中…";
    try {
      const res = await pickLocalDir(cwdInput.value);
      if (!res.cancelled && res.path) {
        applySelectedDir(res.path);
      }
    } catch (err) {
      if (err?.status === 409 || err?.status === 401) {
        toast(err.message || "打开系统目录选择框失败", "attn");
      } else {
        toast("系统目录框暂不可用，已切换为站内浏览");
        openDirPickerDialog(cwdInput.value);
      }
    } finally {
      dirPickBusy = false;
      dirPickBtn.disabled = false;
      dirPickBtn.classList?.remove("busy");
      if (labelSpan) labelSpan.textContent = prevLabel || "选择目录";
    }
  });

  const onCwdTyped = () => {
    $("#launch-error").textContent = "";
    suggestProjectNameFromCwd(cwdInput.value);
  };
  cwdInput?.addEventListener("input", onCwdTyped);
  cwdInput?.addEventListener("change", onCwdTyped);

  $("#l-machines").addEventListener("click", (e) => {
    const b = e.target.closest("[data-m]");
    if (!b) return;
    if (b.dataset.m === pickMachine) return;
    pickMachine = b.dataset.m;
    store.set("machine", pickMachine);
    renderMachinePick(true);
    if (!editingProj) {
      cwdInput.value = "~";
      if (!projNameTouched) projNameInput.value = DEFAULT_PROJECT_NAME;
    }
    renderRecentDirs();
    syncDirPickerMode();
    fillLaunchModels();
  });

  function openLauncher(project = null) {
    editingProj = project;
    projNameTouched = Boolean(editingProj);
    $("#launch-error").textContent = "";
    const savedM = store.get("machine", null);
    const defaultM = sideMachine !== null ? sideMachine : (savedM !== null ? savedM : preferredWorkMachine(""));
    pickMachine = editingProj ? (editingProj.machine || "") : defaultM;
    $("#launch-title").textContent = editingProj ? "编辑项目设置" : "新建项目";
    $("#launch-go").textContent = editingProj ? "保存修改" : "创建项目";
    renderMachinePick(true);

    const wantKind = editingProj?.kind || store.get("kind", "codex");
    const kindVal = wantKind === "agy" ? "antigravity" : wantKind;
    const radio = $$("input[name=kind]").find((r) => r.value === kindVal);
    if (radio && !radio.disabled) radio.checked = true;
    markKinds(true);

    fillLaunchModels(editingProj?.model, editingProj?.effort);
    if (editingProj) {
      projNameInput.value = editingProj.name || DEFAULT_PROJECT_NAME;
      cwdInput.value = editingProj.cwd || "~";
    } else {
      projNameInput.value = DEFAULT_PROJECT_NAME;
      cwdInput.value = "~";
      if (!localHostProbed) probeLocalHost();
    }
    renderRecentDirs();
    syncDirPickerMode();
    sheet.showModal();
  }

  $("#btn-new-project")?.addEventListener("click", () => openLauncher());
  $$("input[name=kind]").forEach((r) => r.addEventListener("change", () => fillLaunchModels()));
  projNameInput?.addEventListener("input", () => { projNameTouched = true; });
  $("#recent").addEventListener("click", (e) => {
    const d = e.target.closest("button")?.dataset.d;
    if (d) applySelectedDir(d);
  });

  $("#launch-form").addEventListener("submit", async (e) => {
    if (e.submitter?.value !== "go") return;
    e.preventDefault();
    const rawKind = $("input[name=kind]:checked").value;
    const kind = rawKind === "antigravity" ? "agy" : rawKind;
    const cwd = cwdInput.value.trim() || "~";
    const seq = launchSeq;
    const go = $("#launch-go");
    if (go.disabled) return;
    go.disabled = true;
    go.textContent = "保存中…";
    $("#launch-error").textContent = "";
    try {
      const info = await modelsFor(rawKind, pickMachine);
      if (seq !== launchSeq || !sheet.open) return;
      const { model, effort } = modelChoice(info, $("#l-model").value, $("#l-effort").value);
      const projBody = {
        name: projNameInput.value.trim() || DEFAULT_PROJECT_NAME,
        machine: pickMachine,
        cwd,
        kind,
        model,
        effort,
      };
      let savedProj;
      if (editingProj) {
        savedProj = (await api(`/api/projects/${encodeURIComponent(editingProj.id)}/update`, { body: projBody })).project;
        toast("已更新项目设置");
      } else {
        savedProj = (await api("/api/projects", { body: projBody })).project;
        if (savedProj) setProjOpen(savedProj.id, true);
      }
      store.set("kind", rawKind);
      store.set("machine", pickMachine);
      saveLastModel(rawKind, pickMachine, model, effort);
      store.set(recentKey(), [cwd, ...store.get(recentKey(), []).filter((d) => d !== cwd)].slice(0, 8));
      sheet.close();
      recheckPendingBuild?.();
      if (!editingProj) toast('已创建项目「' + (savedProj?.name || projBody.name) + '」');
      refreshSessionMeta().catch((err) => toast(err.message, "attn"));
    } catch (err) { $("#launch-error").textContent = err.message; }
    finally { go.disabled = false; go.textContent = editingProj ? "保存修改" : "创建项目"; }
  });

  // ───────────────────────────── viewport (mobile keyboard)
  function setVH() {
    const v = window.visualViewport;
    const root = document.documentElement.style;
    const pinned = [...document.querySelectorAll(".viewer")].filter((el) => el.offsetParent && el.scrollHeight - el.scrollTop - el.clientHeight < 80);
    root.setProperty("--vh", (v ? v.height : innerHeight) + "px");
    pinned.forEach((el) => { el.scrollTop = el.scrollHeight; });
    root.setProperty("--vtop", (v ? Math.max(0, v.offsetTop) : 0) + "px");
  }
  window.visualViewport?.addEventListener("resize", setVH);
  window.visualViewport?.addEventListener("scroll", setVH);
  addEventListener("resize", setVH);
  setVH();

  // ───────────────────────────── boot
  async function boot() {
    const q = new URLSearchParams(location.search);
    const t = q.get("t"), code = q.get("pair");
    if (t || code) {
      try { if (code) await pair(code); else await login(t); }
      catch (err) { if (code) { $("#login-error").textContent = err.message; } }
      history.replaceState(null, "", location.pathname + location.hash);
    }
    try { await api("/api/session"); } catch (err) {
      if (!isLoginVisible()) toast(err.message, "attn");
      return;
    }
    $("#login").hidden = true;
    probeLocalHost(true);
    hydrateNotebookFromCache?.();
    connect();
    restoreSuperDraft();
    const chat = waitSnapshotOrFallback("super");
    const machines = waitSnapshotOrFallback("state");
    const peers = loadHubs();
    // Conversation rendering can start immediately. Restored pane IDs and
    // remote links need their machine and hub routing tables first.
    const hash = location.hash || (narrow() ? "" : store.get("last", "#/collie"));
    if (/^#\/(p|x|h|file|devices|project)(\/|\?|$)/.test(hash)) await Promise.all([machines, peers]);
    if (hash.includes("entry=")) await chat;
    if (isLoginVisible()) return;
    $("#app").hidden = false;
    view = undefined;
    route();
    loadExternal();
    clearInterval(extTimer);
    clearInterval(quotaTimer);
    loadHistory();
    loadQuotas(false);
    // The hub answers the list from its own copy, so this is cheap.
    let tick = 0;
    extTimer = setInterval(() => { loadExternal(); if (++tick % 3 === 0) loadHistory(); }, 3000);
    quotaTimer = setInterval(() => { if (!document.hidden) loadQuotas(false); }, 90000);
    Promise.allSettled([chat, machines]).then(() => {
      if (!isLoginVisible() && typeof prefetchNotebook === "function") {
        prefetchNotebook({ idle: true });
      }
      if (!isLoginVisible() && view === "collie" && typeof scheduleComposerModelPrewarm === "function") {
        scheduleComposerModelPrewarm(1200);
      }
    });
    offerLocalApp();
  }

  // On a computer that serves Collie at 127.0.0.1 (a node, or the hub's own
  // machine), offer to switch there: Chrome installs and opens it as an app
  // only on a secure origin, which the LAN address is not.
  async function offerLocalApp() {
    const local = ["127.0.0.1", "localhost", "[::1]"].includes(location.hostname);
    if (local || !matchMedia("(pointer: fine)").matches || store.get("local-app-off", false)) return;
    let r;
    try { r = await api("/api/local-app"); } catch { return; }
    if (!r.url) return;
    $("#local-app").hidden = false;
    $("#local-app-open").href = r.url;
    $("#local-app-open").title = r.url;
    $("#local-app-open").onclick = async (e) => {
      e.preventDefault();
      try {
        // A one-time code signs the new address in, like scanning a QR code.
        const p = await api("/api/pair/new", { body: { kind: "browser" } });
        location.href = `${r.url}/?pair=${encodeURIComponent(p.code)}${location.hash}`;
      } catch (err) { toast(err.message, "attn"); }
    };
    $("#local-app-x").onclick = () => { store.set("local-app-off", true); $("#local-app").hidden = true; };
  }
  // ───────────────────────────── command palette (⌘K / Ctrl+K) + cross-machine full-text search
  const cmdk = $("#cmdk"), cmdkInput = $("#cmdk-input"), cmdkList = $("#cmdk-list");
  let cmdkItems = [], cmdkIdx = 0, cmdkError = "";
  let cmdkSearchQ = "", cmdkSearchHits = [], cmdkSearchBusy = false, cmdkSearchTimer = null, cmdkSearchSeq = 0, cmdkSearchCtrl = null;
  function abortCmdkSearch() {
    if (cmdkSearchCtrl) {
      try { cmdkSearchCtrl.abort(); } catch {}
      cmdkSearchCtrl = null;
    }
  }

  function highlightMatchHTML(str, needle) {
    const raw = String(str || "");
    if (!needle) return esc(raw);
    const low = raw.toLowerCase(), nLow = needle.toLowerCase();
    const idx = low.indexOf(nLow);
    if (idx < 0) return esc(raw);
    return esc(raw.slice(0, idx)) + `<mark class="cmdk-hl">${esc(raw.slice(idx, idx + needle.length))}</mark>` + esc(raw.slice(idx + needle.length));
  }

  async function runCmdkSearch(q) {
    abortCmdkSearch();
    const trimmed = (q || "").trim();
    if ([...trimmed].length < 2) {
      cmdkSearchQ = "";
      cmdkSearchHits = [];
      cmdkSearchBusy = false;
      return;
    }
    const seq = ++cmdkSearchSeq;
    const ctrl = typeof AbortController === "function" ? new AbortController() : null;
    cmdkSearchCtrl = ctrl;
    cmdkSearchQ = trimmed;
    cmdkSearchBusy = true;
    renderCmdk();
    try {
      const r = await api(`/api/search?q=${encodeURIComponent(trimmed)}`, ctrl ? { signal: ctrl.signal } : {});
      if (seq !== cmdkSearchSeq) return;
      cmdkSearchHits = r.results || [];
    } catch (err) {
      if (err?.name === "AbortError" || seq !== cmdkSearchSeq) return;
      cmdkError = "历史正文检索失败";
      cmdkSearchHits = [];
    } finally {
      if (cmdkSearchCtrl === ctrl) cmdkSearchCtrl = null;
      if (seq === cmdkSearchSeq) {
        cmdkSearchBusy = false;
        if (cmdk?.open) renderCmdk();
      }
    }
  }
  function buildCmdkItems(q) {
    const needle = (q || "").trim().toLowerCase();
    const match = (...parts) => !needle || parts.some((p) => String(p || "").toLowerCase().includes(needle));
    const groups = [];

    const projItems = (state.projects || []).flatMap((p) => [
      {
        key: "project-repo/" + p.id, ico: GH_ICO,
        title: p.name + " · 项目仓库",
        sub: `${machineName(p.machine)} · ${tilde(p.cwd)}${p.github_repo ? " · " + p.github_repo : ""} · 分支与 PR/Issue`,
        meta: "仓库",
        run: () => { location.hash = "#/project/" + encodeURIComponent(p.id); },
      },
      {
        key: "project/" + p.id, ico: GLYPHS.folder,
        title: p.name + " · 项目设置",
        sub: `${machineName(p.machine)} · ${tilde(p.cwd)} · 默认 ${KIND_LABEL[p.kind] || p.kind}`,
        meta: "项目",
        run: () => openLauncher(p),
      },
    ]).filter((x) => match(x.title, x.sub, x.meta));

    const navActs = [
      { ico: GLYPHS.collie, title: "和 Collie 对话", sub: "回到主协调对话界面", meta: "视图", run: () => { location.hash = "#/collie"; } },
      { ico: GLYPHS.folder, title: "新建项目", sub: "绑定某台电脑上的代码库目录，在左侧顶部固定管理", meta: "操作", run: () => openLauncher() },
      { ico: '<svg viewBox="0 0 24 24"><path d="M3 12h4l2.5-6.5 4 13L16 12h5"/></svg>', title: "运行健康", sub: "查看系统运行健康、记忆健康、交付趋势、引擎与存储水位", meta: "导航", run: () => { location.hash = "#/eval"; if (view === "eval") openPanel("eval"); } },
      { ico: '<svg viewBox="0 0 24 24"><path d="M5 4.5A2.5 2.5 0 0 1 7.5 2H19v18H7.5A2.5 2.5 0 0 0 5 22.5z"/><path d="M9 7h6M9 11h6"/></svg>', title: "长期记忆", sub: "按分栏查看或编辑 Collie 的长期指令、经验笔记与归档", meta: "导航", run: () => { location.hash = "#/memory"; } },
      { ico: '<svg viewBox="0 0 24 24"><circle cx="12" cy="13" r="8"/><path d="M12 9v4.2l2.8 1.8M9.5 2h5"/></svg>', title: "定时任务", sub: "创建或管理每日巡检与延后提醒", meta: "导航", run: () => { location.hash = "#/timers"; } },
      { ico: '<svg viewBox="0 0 24 24"><path d="M10 13a5 5 0 0 0 7.07 0l2.12-2.12a5 5 0 0 0-7.07-7.07L10.7 5.2"/><path d="M14 11a5 5 0 0 0-7.07 0L4.8 13.1a5 5 0 0 0 7.07 7.07l1.41-1.41"/></svg>', title: "外部触发（Webhook 与过滤）", sub: "管理 GitHub / 飞书 Webhook 与免唤醒过滤规则", meta: "导航", run: () => { location.hash = "#/hooks"; } },
      { ico: OS_GLYPHS.relay, title: "设备与节点连接", sub: "管理接入电脑、配对二维码与版本升级", meta: "导航", run: () => { location.hash = "#/devices"; } },
      { ico: '<svg viewBox="0 0 24 24"><path d="M4.4 16.4a8.6 8.6 0 1 1 15.2 0"/><path d="M12 13l3.6-3.8"/><circle cx="12" cy="13" r="1.4"/></svg>', title: "查看各电脑与 Agent 模型剩余用量", sub: "打开右上角配额面板并实时刷新 Codex / Claude / Antigravity 额度", meta: "快捷", run: () => { toggleQuotaPop(true); loadQuotas(true); } },
      { ico: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.8-.3 1.7 1.7 0 0 0-1 1.5V21a2 2 0 1 1-4 0v-.1"/></svg>', title: "设置 · Collie 全局配置", sub: "切换 Collie 大脑、默认派活电脑与飞书通知", meta: "设置", run: () => { settingsTab = "collie"; store.set("settingsTab", "collie"); location.hash = "#/settings"; if (view === "settings") openPanel("settings"); } },
      { ico: '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.8-.3 1.7 1.7 0 0 0-1 1.5V21a2 2 0 1 1-4 0v-.1"/></svg>', title: "设置 · 本机界面与通知", sub: "主题外观、字号、默认视图、快捷键与浏览器通知", meta: "设置", run: () => { settingsTab = "local"; store.set("settingsTab", "local"); location.hash = "#/settings"; if (view === "settings") openPanel("settings"); } },
      { ico: THEME_ICONS[prefs.theme()] || THEME_ICONS.system, title: "切换外观主题（浅色 / 深色 / 跟随系统）", sub: `当前：${{ system: "跟随系统", light: "浅色", dark: "深色" }[prefs.theme()]}`, meta: "快捷", run: () => $("#theme-btn")?.click() },
    ].filter((x) => match(x.title, x.sub, x.meta));

    const cmdkSeen = new Set();
    const liveItems = [
      ...state.agents.filter((a) => a.name !== ROUTER && SHOW_SIDE_DOT.has(a.status) && !getSessMeta(a.kind, a.machine, a.session, "p:" + a.pane_id)?.deleted).map((a) => {
        const ck = canonSessKey(a.kind, a.machine, a.session);
        if (ck) cmdkSeen.add(ck);
        return {
          key: "pane/" + a.pane_id, ico: glyph(a), title: title(a), sub: `${KIND_LABEL[a.kind] || a.kind} · ${machineName(a.machine)} · ${tilde(a.cwd)}`,
          meta: STATUS_LABEL[a.status] || a.status, dot: a.status,
          run: () => { location.hash = "#/p/" + encodeURIComponent(a.pane_id); },
        };
      }),
      ...ext.filter((e) => e.live && SHOW_SIDE_DOT.has(e.status) && !getSessMeta(e.kind, e.machine, e.session, "x:" + e.id)?.deleted).map((e) => {
        const ck = canonSessKey(e.kind, e.machine, e.session);
        if (ck) cmdkSeen.add(ck);
        return {
          key: "ext/" + e.id, ico: GLYPHS[e.kind] || GLYPHS.agent, title: extName(e), sub: `${KIND_LABEL[e.kind] || e.kind} · ${machineName(e.machine)}`,
          meta: EXT_STATE[e.status] || "运行中", dot: e.status || "unknown",
          run: () => { location.hash = "#/x/" + encodeURIComponent(e.id); },
        };
      }),
    ].filter((x) => match(x.title, x.sub, x.meta));

    const collieRan = (name) => name === ROUTER || name === "collie-dream";
    const extUpdatedMap = new Map();
    for (const e of ext) {
      const ck = canonSessKey(e.kind, e.machine, e.session);
      if (ck) extUpdatedMap.set(ck, +new Date(e.updated || e.started) || 0);
    }
    const recentItems = [
      ...state.agents.filter((a) => a.name !== ROUTER && !SHOW_SIDE_DOT.has(a.status) && !getSessMeta(a.kind, a.machine, a.session, "p:" + a.pane_id)?.deleted).map((a) => {
        const ck = canonSessKey(a.kind, a.machine, a.session);
        if (ck) cmdkSeen.add(ck);
        const ts = (ck && extUpdatedMap.get(ck)) || Date.now();
        return {
          t: new Date(ts), key: "pane/" + a.pane_id, ico: glyph(a), title: title(a),
          sub: `${KIND_LABEL[a.kind] || a.kind} · ${machineName(a.machine)} · ${tilde(a.cwd)}`, meta: ago(new Date(ts).toISOString()),
          run: () => { location.hash = "#/p/" + encodeURIComponent(a.pane_id); },
        };
      }),
      ...ext.filter((e) => !(e.live && SHOW_SIDE_DOT.has(e.status)) && !getSessMeta(e.kind, e.machine, e.session, "x:" + e.id)?.deleted).flatMap((e) => {
        const ck = canonSessKey(e.kind, e.machine, e.session);
        if (ck && cmdkSeen.has(ck)) return [];
        if (ck) cmdkSeen.add(ck);
        return [{
          t: new Date(e.updated || e.started), key: "ext/" + e.id, ico: GLYPHS[e.kind] || GLYPHS.agent, title: extName(e),
          sub: `${KIND_LABEL[e.kind] || e.kind} · ${machineName(e.machine)} · ${tilde(e.cwd)}`, meta: ago(e.updated || e.started),
          run: () => { location.hash = "#/x/" + encodeURIComponent(e.id); },
        }];
      }),
      ...hist.filter((h) => !collieRan(h.name) && !getSessMeta(h.kind, h.machine, h.session, "h:" + h.id)?.deleted).flatMap((h) => {
        const ck = canonSessKey(h.kind, h.machine, h.session);
        if (ck && cmdkSeen.has(ck)) return [];
        if (ck) cmdkSeen.add(ck);
        return [{
          t: new Date(h.ended), key: "history/" + h.id, ico: GLYPHS[h.kind] || GLYPHS.agent, title: histName(h),
          sub: `${KIND_LABEL[h.kind] || h.kind} · ${machineName(h.machine)} · ${tilde(h.cwd)}`, meta: ago(h.ended),
          run: () => { location.hash = "#/h/" + encodeURIComponent(h.id); },
        }];
      }),
    ].sort((a, b) => b.t - a.t).filter((x) => match(x.title, x.sub, x.meta)).slice(0, needle ? 20 : 8);

    if (projItems.length) groups.push(["项目快捷新建", projItems]);
    if (liveItems.length) groups.push(["进行中的会话", liveItems]);
    if ([...needle].length >= 2 && (cmdkSearchHits.length || cmdkSearchBusy)) {
      const ftItems = cmdkSearchHits.map((h) => {
        const where = h.kind === "collie" ? "Collie 主对话" : `${KIND_LABEL[h.kind] || h.kind} · ${machineName(h.machine)}${h.cwd ? " · " + tilde(h.cwd) : ""}`;
        return {
          key: "hit/" + h.hash, ico: h.kind === "collie" ? GLYPHS.collie : (GLYPHS[h.kind] || GLYPHS.agent),
          title: h.title || "会话",
          sub: where,
          snippet: h.snippet || "",
          meta: h.updated ? ago(h.updated) : "正文命中",
          run: () => { if (h.hash) location.hash = h.hash; },
        };
      });
      groups.push([cmdkSearchBusy ? "跨机对话正文检索（搜索中…）" : `跨机对话正文检索 (${ftItems.length})`, ftItems]);
    }
    if (navActs.length) groups.push(["导航与快捷操作", navActs]);
    if (recentItems.length) groups.push(["最近会话", recentItems]);
    return groups;
  }
  function renderCmdk() {
    const rawQ = cmdkInput.value;
    const needle = (rawQ || "").trim();
    const groups = buildCmdkItems(rawQ);
    const ids = new Map();
    cmdkIdx = Math.max(0, Math.min(cmdkIdx, groups.reduce((n, g) => n + g[1].length, 0) - 1));
    cmdkItems = [];
    let html = "";
    for (const [sec, list] of groups) {
      html += `<div class="cmdk-sec">${esc(sec)}</div>`;
      if (!list.length && cmdkSearchBusy && sec.includes("正文检索")) {
        html += `<div class="cmdk-searching">正在跨电脑检索历史对话正文…</div>`;
        continue;
      }
      for (const it of list) {
        const idx = cmdkItems.length;
        const key = it.key || it.title;
        const ordinal = ids.get(key) || 0;
        ids.set(key, ordinal + 1);
        it.option = optionID("cmd-" + ordinal, key);
        cmdkItems.push(it);
        html += `<button type="button" class="cmdk-item${idx === cmdkIdx ? " on" : ""}" data-ci="${idx}" id="${it.option}" tabindex="-1" role="option" aria-selected="${idx === cmdkIdx}">
          <span class="ci-ico">${it.ico}</span>
          <span class="ci-main">
            <div class="ci-title">${highlightMatchHTML(it.title, needle)}</div>
            <div class="ci-sub">${esc(it.sub)}</div>
            ${it.snippet ? `<div class="ci-snip">${highlightMatchHTML(it.snippet, needle)}</div>` : ""}
          </span>
          <span class="ci-meta">${it.dot ? `<span class="dot ${esc(it.dot)}"></span>` : ""}${esc(it.meta || "")}</span>
        </button>`;
      }
    }
    cmdkList.innerHTML = html + (cmdkError ? readStateHTML("error", cmdkError)
      : cmdkSearchBusy ? readStateHTML("loading") : html ? "" : readStateHTML("empty", "没有找到匹配的会话、操作或对话内容"));
    syncOptions(cmdkInput, true, cmdkItems[cmdkIdx]?.option);
    cmdkList.querySelector(".cmdk-item.on")?.scrollIntoView({ block: "nearest" });
  }
  function openCmdk() {
    if (!cmdk || !$("#app") || $("#app").hidden) return;
    if (cmdk.open) { cmdk.close(); recheckPendingBuild?.(); return; }
    closePick();
    clearTimeout(cmdkSearchTimer);
    abortCmdkSearch();
    cmdkSearchSeq++;
    cmdkSearchQ = "";
    cmdkSearchHits = [];
    cmdkSearchBusy = false;
    cmdkError = "";
    cmdkInput.value = "";
    cmdkIdx = 0;
    renderCmdk();
    cmdk.showModal();
    cmdkInput.focus();
  }
  $("#cmdk-btn")?.addEventListener("click", openCmdk);
  $("#cmdk-close")?.addEventListener("click", () => { cmdk?.close(); recheckPendingBuild?.(); });
  cmdk?.addEventListener("close", () => {
    syncOptions(cmdkInput, false);
    clearTimeout(cmdkSearchTimer);
    abortCmdkSearch();
    cmdkSearchSeq++;
    cmdkSearchBusy = false;
    recheckPendingBuild?.();
  });
  cmdk?.addEventListener("click", (e) => {
    if (e.target === cmdk) { cmdk.close(); recheckPendingBuild?.(); return; }
    const b = e.target.closest(".cmdk-item[data-ci]");
    if (!b) return;
    const it = cmdkItems[+b.dataset.ci];
    cmdk.close();
    recheckPendingBuild?.();
    it?.run();
  });
  cmdkInput?.addEventListener("input", () => {
    cmdkIdx = 0;
    const q = cmdkInput.value.trim();
    cmdkError = "";
    cmdkSearchSeq++;
    abortCmdkSearch();
    cmdkSearchHits = [];
    clearTimeout(cmdkSearchTimer);
    if ([...q].length < 2) {
      abortCmdkSearch();
      cmdkSearchSeq++;
      cmdkSearchHits = [];
      cmdkSearchBusy = false;
      renderCmdk();
      return;
    }
    cmdkSearchBusy = true;
    renderCmdk();
    cmdkSearchTimer = setTimeout(() => runCmdkSearch(q), 220);
  });
  cmdk?.addEventListener("keydown", (e) => {
    if (!cmdkItems.length) return;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      cmdkIdx = (cmdkIdx + (e.key === "ArrowDown" ? 1 : -1) + cmdkItems.length) % cmdkItems.length;
      renderCmdk();
    } else if (e.key === "Enter" && !e.isComposing) {
      e.preventDefault();
      const it = cmdkItems[cmdkIdx];
      cmdk.close();
      it?.run();
    }
  });
  document.addEventListener("keydown", (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k" && !e.shiftKey && !e.altKey) {
      e.preventDefault();
      openCmdk();
    }
  });

  boot();
