(source) => {
  document.documentElement.innerHTML =
    '<head><meta charset="utf-8">' +
    '<meta http-equiv="Content-Security-Policy" content="default-src \'none\'; script-src \'unsafe-inline\'; style-src \'unsafe-inline\'; img-src data:">' +
    '<style>' +
    'html,body{margin:0;padding:0}' +
    '#frame{display:inline-block;box-sizing:content-box}' +
    '#frame svg{display:block}' +
    '</style></head><body><div id="frame"></div></body>';
  const script = document.createElement('script');
  script.textContent = source;
  document.head.appendChild(script);
  return typeof globalThis.mermaid === 'object' && globalThis.mermaid !== null;
}
