// Just enough of a browser to run the page in Node: elements, simple selectors,
// focus, windows and storage. Writing HTML is an error, because every text from
// the service must arrive as text.
import vm from "node:vm";

// Cut the last part off a selector: ["dialog", ">", ".close"].
function cut(selector) {
  let depth = 0;
  for (let i = selector.length - 1; i > 0; i--) {
    if (")]".includes(selector[i])) depth++;
    else if ("([".includes(selector[i])) depth--;
    else if (!depth && " >+~".includes(selector[i])) {
      let from = i;
      while (" >+~".includes(selector[from - 1])) from--;
      return [selector.slice(0, from), selector.slice(from, i + 1).trim() || " ", selector.slice(i + 1)];
    }
  }
  return ["", "", selector];
}
const matches = (node, list) =>
  list.split(/,(?![^(]*\))/).some((selector) => {
    const [before, how, own] = cut(selector.trim());
    if (!simple(node, own)) return false;
    const siblings = node.parentElement?.children.slice(0, node.parentElement.children.indexOf(node)) || [];
    if (how === "") return true;
    if (how === " ") return !!node.parentElement?.closest(before);
    if (how === ">") return !!node.parentElement && matches(node.parentElement, before);
    return (how === "+" ? siblings.slice(-1) : siblings).some((n) => matches(n, before));
  });
const step = /#[\w-]+|\.[\w-]+|\[[^\]]+\]|:[\w-]+(?:\((?:[^()]|\([^()]*\))*\))?/g;
function simple(node, selector) {
  const tag = selector.match(/^[\w-]*/)[0],
    rest = selector.slice(tag.length);
  if (rest.replace(step, "")) throw new Error("selector not supported: " + selector);
  if (tag && node.tagName !== tag.toUpperCase()) return false;
  return (rest.match(step) || []).every((part) => {
    if (part[0] === "#") return node.id === part.slice(1);
    if (part[0] === ".") return node.classList.contains(part.slice(1));
    if (part[0] === "[") {
      const [, name, sign, value] = part.match(/^\[([\w-]+)(?:(\*?=)"?([^"\]]*)"?)?\]$/);
      const own = node.getAttribute(name);
      return own !== null && (!sign || (sign === "=" ? own === value : own.includes(value)));
    }
    const [, name, inner] = part.match(/^:([\w-]+)(?:\((.*)\))?$/);
    if (name === "not") return !matches(node, inner);
    if (name === "is") return matches(node, inner);
    if (name === "has")
      return inner.startsWith(">")
        ? node.children.some((n) => matches(n, inner.slice(1).trim()))
        : !!node.querySelector(inner);
    const states = {
      checked: node.checked,
      disabled: node.disabled,
      enabled: !node.disabled,
      focus: node.document.activeElement === node,
      "popover-open": node.shown,
    };
    if (!(name in states)) throw new Error("selector not supported: " + selector);
    return states[name];
  });
}

class Item {
  parentElement = null;
  remove() {
    if (!this.parentElement) return;
    this.parentElement.childNodes = this.parentElement.childNodes.filter((n) => n !== this);
    this.parentElement = null;
  }
  put(offset, items) {
    const parent = this.parentElement;
    for (const item of items) item.remove?.();
    parent.childNodes.splice(parent.childNodes.indexOf(this) + offset, 0, ...parent.own(items));
  }
  before(...items) {
    this.put(0, items);
  }
  after(...items) {
    this.put(1, items);
  }
  replaceWith(...items) {
    this.put(1, items);
    this.remove();
  }
}
class Text extends Item {
  constructor(text) {
    super();
    this.textContent = text;
  }
}
const reflected = {
  ariaLabel: "aria-label",
  title: "title",
  lang: "lang",
  name: "name",
  type: "type",
  placeholder: "placeholder",
};
class Element extends Item {
  childNodes = [];
  attributes = new Map();
  className = "";
  style = {};
  dataset = {};
  hidden = false;
  disabled = false;
  checked = false;
  open = false;
  shown = false;
  text = "";
  chosen = 0;
  constructor(document, tag) {
    super();
    Object.assign(this, { document, tagName: tag.toUpperCase() });
    this.tabIndex = ["button", "input", "select", "textarea", "summary", "a"].includes(tag) ? 0 : -1;
  }
  own(items) {
    return items
      .flatMap((n) => (n instanceof Element && n.tagName === "#FRAGMENT" ? n.childNodes.splice(0) : [n]))
      .map((n) => {
        const item = n instanceof Item ? n : new Text(String(n));
        item.parentElement = this;
        return item;
      });
  }
  append(...items) {
    for (const item of items) item?.remove?.();
    this.childNodes.push(...this.own(items));
  }
  prepend(...items) {
    for (const item of items) item?.remove?.();
    this.childNodes.unshift(...this.own(items));
  }
  insertBefore(item, next) {
    if (next) next.before(item);
    else this.append(item);
  }
  replaceChildren(...items) {
    for (const n of [...this.childNodes]) n.remove();
    this.append(...items);
  }
  get children() {
    return this.childNodes.filter((n) => n instanceof Element);
  }
  get childElementCount() {
    return this.children.length;
  }
  get firstChild() {
    return this.childNodes[0] ?? null;
  }
  get firstElementChild() {
    return this.children[0] ?? null;
  }
  get lastElementChild() {
    return this.children.at(-1) ?? null;
  }
  get nextElementSibling() {
    return this.parentElement?.children[this.parentElement.children.indexOf(this) + 1] ?? null;
  }
  get previousElementSibling() {
    return this.parentElement?.children[this.parentElement.children.indexOf(this) - 1] ?? null;
  }
  get isConnected() {
    return this === this.document.body || !!this.parentElement?.isConnected;
  }
  get textContent() {
    return this.childNodes.map((n) => n.textContent).join("");
  }
  set textContent(text) {
    this.replaceChildren(...(text === "" ? [] : [String(text)]));
  }
  set innerHTML(_) {
    throw new Error("text must never become HTML");
  }
  set outerHTML(_) {
    throw new Error("text must never become HTML");
  }
  insertAdjacentHTML() {
    throw new Error("text must never become HTML");
  }
  get classList() {
    const list = () => this.className.split(/\s+/).filter(Boolean);
    return {
      contains: (name) => list().includes(name),
      add: (name) => (this.className = [...new Set([...list(), name])].join(" ")),
      toggle: (name, on) =>
        (this.className = [...list().filter((n) => n !== name), ...(on ? [name] : [])].join(" ")),
    };
  }
  setAttribute(name, value) {
    this.attributes.set(name, String(value));
  }
  removeAttribute(name) {
    this.attributes.delete(name);
  }
  getAttribute(name) {
    if (name === "class") return this.className;
    if (name === "hidden") return this.hidden ? "" : null;
    if (name.startsWith("data-")) return this.dataset[name.slice(5)] ?? null;
    return this.attributes.get(name) ?? null;
  }
  closest(selector) {
    for (let node = this; node; node = node.parentElement) if (matches(node, selector)) return node;
    return null;
  }
  matches(selector) {
    return matches(this, selector);
  }
  querySelectorAll(selector) {
    return this.children.flatMap((n) => [
      ...(matches(n, selector) ? [n] : []),
      ...n.querySelectorAll(selector),
    ]);
  }
  querySelector(selector) {
    return this.querySelectorAll(selector)[0] ?? null;
  }
  contains(other) {
    for (let node = other; node; node = node.parentElement) if (node === this) return true;
    return false;
  }
  focus() {
    this.document.focused = this;
  }
  click() {
    if (this.disabled) return;
    if (this.type === "checkbox") this.checked = !this.checked;
    if (this.type === "radio") this.checked = true;
    const event = { target: this, preventDefault() {} };
    const answers = [this.onclick?.(event)];
    if (["checkbox", "radio"].includes(this.type)) answers.push(this.onchange?.(event));
    for (let node = this; node; node = node.parentElement) {
      if (node !== this) node.onclick?.(event);
      if (this.type) node.onchange?.(event);
    }
    return Promise.all(answers);
  }
  get options() {
    return this.children;
  }
  get selectedIndex() {
    return this.options.length ? this.chosen : -1;
  }
  set selectedIndex(index) {
    this.chosen = index;
  }
  get value() {
    return this.tagName === "SELECT" ? (this.options[this.chosen]?.text ?? "") : this.text;
  }
  set value(value) {
    if (this.tagName === "SELECT") this.chosen = this.options.findIndex((o) => o.text === String(value));
    else this.text = String(value);
  }
  get valueAsNumber() {
    return this.text === "" ? NaN : Number(this.text);
  }
  get length() {
    return this.options.length;
  }
  checkValidity() {
    return true;
  }
  reportValidity() {
    return true;
  }
  setCustomValidity() {}
  scrollIntoView() {}
  addEventListener(name, run) {
    this["on" + name] = run;
  }
  getBoundingClientRect() {
    return { bottom: 0, right: 0, top: 0, left: 0 };
  }
  showModal() {
    this.open = true;
  }
  close() {
    if (!this.open) return;
    this.open = false;
    this.onclose?.();
  }
  hidePopover() {
    this.shown = false;
  }
  // The answer to a form opens in the frame that it names.
  async submit() {
    const [frame, answer] = [this.document.querySelector(`[name="${this.target}"]`), this.document.answer];
    const fields = Object.fromEntries(this.children.map((n) => [n.name, n.value]));
    const reply = await answer({ Action: "form", ...fields });
    if (!(reply instanceof Response)) return; // A download changes nothing on the page.
    const body = { textContent: await reply.text() };
    frame.contentDocument = { body, contentType: reply.headers.get("Content-Type").split(";")[0] };
    await frame.onload();
  }
}
for (const [property, attribute] of Object.entries(reflected))
  Object.defineProperty(Element.prototype, property, {
    get() {
      return this.attributes.get(attribute) ?? (property === "ariaLabel" ? null : "");
    },
    set(value) {
      this.attributes.set(attribute, String(value));
    },
  });

const storage = () => {
  const kept = new Map();
  return { getItem: (key) => kept.get(key) ?? null, setItem: (key, value) => kept.set(key, value) };
};

// Start a page. answer(request) returns what the service says: an object, or a
// Response for anything else. Timers only run when the test asks for it.
export function open(html, answer, { session = storage() } = {}) {
  const requests = [],
    timers = new Map(),
    listeners = {},
    past = [];
  let ids = 0;
  const document = { focused: null, hidden: false, title: "", answer };
  const create = (tag) => new Element(document, tag);
  document.body = create("body");
  for (const [, tag, rest] of html.split("<script")[0].matchAll(/<(\w+)([^>]*\bid="[^>]*)>/g)) {
    const node = create(tag);
    node.id = rest.match(/\bid="([^"]+)"/)[1];
    node.className = rest.match(/\bclass="([^"]+)"/)?.[1] || "";
    if (node.id === "body") document.body.querySelector("#dialog").append(node);
    else document.body.append(node);
  }
  Object.assign(document, {
    documentElement: { lang: html.match(/<html lang="(\w+)"/)[1], clientWidth: 1280 },
    createElement: create,
    createElementNS: (_, tag) => create(tag),
    createDocumentFragment: () => create("#fragment"),
    getElementById: (id) => document.body.querySelector("#" + id),
    querySelector: (selector) => document.body.querySelector(selector),
    querySelectorAll: (selector) => document.body.querySelectorAll(selector),
  });
  Object.defineProperty(document, "activeElement", {
    get: () => (document.focused?.isConnected ? document.focused : document.body),
  });
  const state = { value: null };
  const page = {
    document,
    console,
    URL,
    Intl,
    Blob,
    TextEncoder,
    location: { pathname: "/", search: "", reload: () => (page.reloaded = true) },
    sessionStorage: session,
    localStorage: storage(),
    history: {
      get state() {
        return state.value;
      },
      pushState(value) {
        past.push(state.value);
        state.value = structuredClone(value);
      },
      replaceState(value) {
        state.value = structuredClone(value);
      },
    },
    innerHeight: 900,
    getSelection: () => ({ isCollapsed: true }),
    addEventListener: (name, run) => (listeners[name] = run),
    setTimeout: (run, wait) => (timers.set(++ids, { run, wait }), ids),
    clearTimeout: (id) => timers.delete(id),
    async fetch(_, { body }) {
      const request = JSON.parse(body);
      requests.push(request);
      const reply = await answer(request);
      return reply instanceof Response ? reply : Response.json(reply);
    },
    Option: function (text, value, _, chosen) {
      const option = create("option");
      option.append(text);
      option.text = String(value ?? text);
      if (chosen) queueMicrotask(() => option.parentElement && (option.parentElement.value = option.text));
      return option;
    },
  };
  page.window = page.top = page;
  vm.createContext(page);
  vm.runInContext(html.match(/<script nonce="[^"]*">([^]*)<\/script>/)[1], page, { filename: "page.js" });
  const settle = async () => {
    for (let i = 0; i < 30; i++) await new Promise((next) => setImmediate(next));
  };
  return {
    page,
    requests,
    document,
    timers,
    settle,
    // Run something in the page, with its own functions and variables.
    run: async (code) => {
      const result = await vm.runInContext(`(async () => (${code}))()`, page);
      await settle();
      return result;
    },
    button: (text, within = document.body) =>
      within.querySelectorAll("button").find((b) => b.textContent.trim() === text || b.ariaLabel === text),
    // Let the longest wait pass.
    async wait() {
      const waiting = [...timers];
      timers.clear();
      for (const [, { run }] of waiting) run();
      await settle();
    },
    async fire(name) {
      listeners[name]?.({});
      await settle();
    },
    async back() {
      state.value = past.pop() ?? null;
      listeners.popstate?.({ state: state.value });
      await settle();
    },
  };
}
