async ({ source, theme, scale, maxSide, padding }) => {
  const mermaid = globalThis.mermaid;
  const dark = theme === 'dark';
  const background = dark ? '#1e1e1e' : '#ffffff';
  const renderID = 'switchboard-mermaid-' + Date.now();
  const cleanup = () => {
    for (const stray of document.querySelectorAll('[id^="dswitchboard-mermaid-"], [id^="switchboard-mermaid-"]')) {
      if (!stray.closest('#frame')) stray.remove();
    }
  };
  const describe = (err) => {
    cleanup();
    const message = String((err && (err.message || err.str)) || err || 'unknown error').trim();
    let line = 0;
    const match = /line (\d+)/i.exec(message);
    if (match) {
      line = Number(match[1]);
    } else if (err && err.hash && err.hash.loc && err.hash.loc.first_line) {
      line = Number(err.hash.loc.first_line);
    }
    return { error: message, line };
  };

  mermaid.initialize({
    startOnLoad: false,
    securityLevel: 'strict',
    theme: dark ? 'dark' : 'default',
    darkMode: dark,
    themeVariables: { background },
  });

  const frame = document.getElementById('frame');
  frame.innerHTML = '';
  document.body.style.background = background;
  frame.style.background = background;

  try {
    await mermaid.parse(source);
  } catch (err) {
    return describe(err);
  }

  let svgText;
  try {
    const out = await mermaid.render(renderID, source);
    svgText = out.svg;
  } catch (err) {
    return describe(err);
  }
  cleanup();

  frame.innerHTML = svgText;
  const svg = frame.querySelector('svg');
  if (!svg) {
    return { error: 'Mermaid produced no image for this diagram.', line: 0 };
  }
  let width = 0;
  let height = 0;
  const viewBox = svg.viewBox && svg.viewBox.baseVal;
  if (viewBox && viewBox.width > 0 && viewBox.height > 0) {
    width = viewBox.width;
    height = viewBox.height;
  } else {
    const box = svg.getBoundingClientRect();
    width = box.width;
    height = box.height;
  }
  if (!(width > 0 && height > 0)) {
    return { error: 'Mermaid produced an empty image for this diagram.', line: 0 };
  }
  let factor = scale;
  const largest = (Math.max(width, height) + 2 * padding) * factor;
  if (largest > maxSide) {
    factor = factor * maxSide / largest;
  }
  const inset = Math.min(Math.floor((maxSide - 1) / 2), Math.round(padding * factor));
  const contentLimit = maxSide - 2 * inset;
  svg.removeAttribute('style');
  svg.style.maxWidth = 'none';
  svg.setAttribute('width', String(Math.min(contentLimit, Math.ceil(width * factor))));
  svg.setAttribute('height', String(Math.min(contentLimit, Math.ceil(height * factor))));
  frame.style.padding = inset + 'px';
  return { error: '', line: 0 };
}
