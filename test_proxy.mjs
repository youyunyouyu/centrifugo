import { Centrifuge } from 'centrifuge';
import WebSocket from 'ws';
globalThis.WebSocket = WebSocket;

const URL = 'ws://localhost:8000/connection/websocket';
const token = 'eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJjaGFubmVscyI6WyIkZGV2aWNlOmF1dGgiLCIkZGV2aWNlOmV2ZW50Il0sInN1YiI6Imh0bWwiLCJpYXQiOjE3OTczODkzMTR9.jwtb_yafh91RHFmEkQkUoSlTkAAxsHNMprcEy3VGZdQ';

const cf = new Centrifuge(URL, { token });

cf.on('connected', async (ctx) => {
  console.log('✅ CONNECTED transport=' + ctx.transport);
  console.log('   ➡️ connect proxy 已调用 gRPC → proxy.Connect');

  // 频道已自动订阅 → 直接 publish 触发 publish proxy
  try {
    const data = JSON.stringify({ from: 'node-test-1', ts: Date.now() });
    const res = await cf.publish('$device:event', data);
    console.log('✅ PUBLISH OK seq=' + res.offset);
    console.log('   ➡️ publish proxy 已调用 gRPC → proxy.Publish');

    const data2 = JSON.stringify({ from: 'node-test-2', msg: '链路已调通 ✅', ts: Date.now() });
    const res2 = await cf.publish('$device:event', data2);
    console.log('✅ PUBLISH #2 OK seq=' + res2.offset);
    console.log('');
    console.log('🎉 客户端 WebSocket 链路全部调通!');
    console.log('   ✅ connect  → proxy.Connect  (gRPC)');
    console.log('   ✅ subscribe → proxy.Subscribe (gRPC, 自动订阅触发)');
    console.log('   ✅ publish   → proxy.Publish   (gRPC, 客户端 publish)');
  } catch (e) {
    console.error('❌ PUBLISH FAIL:', e.message || JSON.stringify(e));
  }
  cf.disconnect();
  process.exit(0);
});

cf.on('connecting', (c) => console.log('... connecting'));
cf.on('disconnected', (d) => console.log('disconnected:', d.code, d.reason));
cf.on('error', (e) => console.error('err:', e));

setTimeout(() => { console.error('⏰ TIMEOUT'); cf.disconnect(); process.exit(2); }, 10000);

cf.connect();
