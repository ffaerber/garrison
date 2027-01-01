import test from 'node:test';
import assert from 'node:assert/strict';
import { ability, deviceName, deviceID, keyBytes, sameKey } from '../src/lib/push.js';

const win = (o = {}) => ({ isSecureContext: true, PushManager: {}, Notification: { permission: o.permission || 'default' },
  matchMedia: () => ({ matches: !!o.installed }), ...o.w,
  navigator: { userAgent: o.ua || 'Mozilla/5.0 (Linux; Android 16) Chrome/149 Mobile Safari/537.36', serviceWorker: {}, maxTouchPoints: o.touch || 0, ...o.n } });
const iphone = 'Mozilla/5.0 (iPhone; CPU iPhone OS 26_2 like Mac OS X) AppleWebKit/605 Version/26.2 Mobile/15E148 Safari/604.1';
const mac = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605 Version/26.2 Safari/605.1.15';

test('what stands between a browser and notifications', () => {
  assert.equal(ability(win()), '');
  assert.equal(ability(win({ permission: 'denied' })), 'blocked');
  assert.equal(ability(win({ w: { PushManager: undefined } })), 'none');
  assert.equal(ability(win({ w: { isSecureContext: false } })), 'insecure');
  // An iPhone has no PushManager until the page is on the home screen.
  assert.equal(ability(win({ ua: iphone, w: { PushManager: undefined } })), 'home-screen');
  assert.equal(ability(win({ ua: iphone, installed: true })), '');
  assert.equal(ability(win({ ua: iphone, n: { standalone: true } })), '');
  assert.equal(ability(win({ ua: mac })), '');
  assert.equal(ability(win({ ua: mac, touch: 5 })), 'home-screen'); // an iPad
});

test('a device has a name people know', () => {
  assert.equal(deviceName(win().navigator.userAgent), 'Chrome on Android');
  assert.equal(deviceName(iphone), 'Safari on iPhone');
  assert.equal(deviceName('Mozilla/5.0 (X11; Linux x86_64; rv:150.0) Gecko/20100101 Firefox/150.0'), 'Firefox on Linux');
  assert.equal(deviceName('Mozilla/5.0 (Windows NT 10.0) Chrome/149 Safari/537.36 Edg/149.0'), 'Edge on Windows');
});

test('the key, and a subscription made with it', async () => {
  const key = Buffer.from(Uint8Array.from({ length: 65 }, (_, i) => 255 - i)).toString('base64url');
  assert.equal(keyBytes(key).length, 65);
  assert.ok(sameKey(keyBytes(key).buffer, key));
  assert.ok(!sameKey(new Uint8Array(65).buffer, key));
  // As the API makes it: TestADevicesID in control-plane/internal/home.
  assert.equal(await deviceID('https://push.example/abc'), 'f7a263f8786e9f9540c48a757245e312');
});
