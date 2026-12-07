import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';
import assert from 'node:assert/strict';
import test from 'node:test';
import { webcrypto } from 'node:crypto';

const html = readFileSync(new URL('./wallet.html', import.meta.url), 'utf8');

function openPage(pathname = '/post.site') {
  const elements = new Map(), messages = [], timers = new Map();
  let receive;
  const document = { getElementById(id) {
    if (!elements.has(id)) elements.set(id, { value: '', textContent: '', replaceChildren() {} });
    return elements.get(id);
  }};
  const page = { crypto: webcrypto, document, Option: class {constructor(label, value) { this.value = value; }}, location: { pathname }, window: {
    addEventListener() {}, chrome: { webview: {
      addEventListener(_, handler) { receive = handler; }, postMessage(message) { messages.push(message); }
    }}
  }, setTimeout(fn) { const id = Symbol(); timers.set(id, fn); return id; },
     clearTimeout(id) { timers.delete(id); } };
  runInNewContext(html.match(/<script>([\s\S]*?)<\/script>/)[1], page);
  return { messages, timers, page, el: id => document.getElementById(id),
    reply(message, data) { receive({ data: { ...message, reply: JSON.stringify(data) } }); } };
}

test('wallet deep links stay idle and unanswered native requests expire', async () => {
  const { messages, timers, page, el } = openPage();
  assert.equal(el('term').value, 'post.site');
  assert.equal(messages.length, 0);
  el('reload').onclick();
  assert.deepEqual(messages.map(m => m.op), ['wallets', 'list', 'tip', 'lookup']);
  for (const timeout of timers.values()) timeout();
  await new Promise(resolve => setImmediate(resolve));
  assert.match(el('result').textContent, /timed out/);
  assert.equal(runInNewContext('pending.size', page), 0);
});

test('send form preserves base units and accepts only its own document receipt', async () => {
  const { messages, el, reply } = openPage(), tick = () => new Promise(resolve => setImmediate(resolve));
  const from = 'a'.repeat(64), to = 'b'.repeat(64), txid = 'c'.repeat(64);
  el('sender').value = from;
  el('recipient').value = to.toUpperCase();
  el('amount').value = '90071992.54740993';
  const finished = el('send').onsubmit({preventDefault() {}});
  const send = messages[0];
  assert.equal(send.op, 'send');
  assert.equal(send.value, from + '/' + to + '/9007199254740993/' + '0'.repeat(32));
  reply({ ...send, documentId: 'wrong-document' }, { txid, status:'submitted' });
  await tick();
  assert.equal(messages.length, 1);
  reply(send, { txid, status:'submitted' });
  await tick();
  assert.equal(messages[1].op, 'status');
  assert.equal(messages[1].value, txid);
  reply(messages[1], { included:true, confirmations:3 });
  await tick();
  assert.equal(messages[2].op, 'lookup');
  reply(messages[2], { balance:'1.00000000', nonce_text:'9007199254740993' });
  await finished;
  assert.match(el('receipt').textContent, /3 confirmation/);
  assert.match(el('account').textContent, /Nonce 9007199254740993/);
});

test('wallet home restores local receipts before any chain read', async () => {
  for (const [status, text, hidden] of [['confirmed', /Confirmed/, false], ['rejected', /node rejected/, true],
      ['nonce conflict', /uses this nonce/, true], ['submission unconfirmed', /unconfirmed/, false]]) {
    const { messages, el, reply } = openPage('/');
    const from = 'a'.repeat(64), to = 'b'.repeat(64), txid = 'c'.repeat(64);
    reply(messages[0], [{label:'wallet', address:from, receipt:{status, to, txid, amount:'1.5', nonce:'4', recorded:123}}]);
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(messages.map(m => m.op), ['wallets']);
    assert.equal(el('receipt').textContent, txid);
    assert.match(el('payment').textContent, text);
    assert.ok(el('payment').textContent.includes('1.5 LTX to ' + to));
    assert.match(el('payment').textContent, /Nonce 4/);
    assert.equal(el('check').hidden, hidden);
  }
});

test('retry retains the payment ID and Send again alone starts another intent', async () => {
  const { messages, page, el } = openPage();
  const from = 'a'.repeat(64), to = 'b'.repeat(64), txid = 'c'.repeat(64);
  el('sender').value = from; el('recipient').value = to; el('amount').value = '1';
  const ids = [];
  page.mockRequest = async (op, value) => {
    if (op === 'send') {
      ids.push(value.split('/')[3]);
      if (ids.length === 1 || ids.length === 3) throw new Error('lost reply');
      return {txid, to, amount:'1.00000000', status:'confirmed', request_id:ids.at(-1)};
    }
    return {};
  };
  runInNewContext('request = mockRequest', page);
  for (const button of ['review','review','again','review']) {
    await el('send').onsubmit({preventDefault() {}, submitter:el(button)});
  }
  assert.equal(ids.length, 4);
  assert.equal(ids[0], ids[1]);
  assert.notEqual(ids[1], ids[2]);
  assert.equal(ids[2], ids[3]);
  assert.equal(messages.length, 0);
});
