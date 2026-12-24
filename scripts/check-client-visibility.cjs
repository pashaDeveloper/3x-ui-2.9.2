const fs = require('node:fs');
const assert = require('node:assert/strict');
const html = fs.readFileSync('web/html/inbounds.html', 'utf8');
const Protocols = {WIREGUARD:'wireguard'};
const methods = eval('({' + html.slice(html.indexOf('      ownsClient('), html.indexOf('      searchInbounds(key)')) + '})');
methods.getInboundClients = row => row.clients;
methods.isClientOnline = () => true;
const row = {
  enable:true,
  clientVisibility:{default:false,'email:mine':true,'email:other':false,'peer:own':true},
  clients:['Other','Mine','Legacy'].map(email => ({email,enable:true})),
  clientStats:[{email:'Other',debtPeriods:1,total:1,up:2,down:0}]
};
assert.deepEqual(methods.visibleClients(row).map(c=>c.email),['Mine']);
const counts = methods.getClientCounts(row,row);
assert.equal(counts.clients,1);
assert.deepEqual(counts.online,['Mine']);
assert.deepEqual(counts.debtors,[]);
assert.deepEqual(counts.depleted,[]);
assert.equal(row.clients.length,3);
assert.deepEqual(methods.visiblePeers(row,[{publicKey:'own'},{publicKey:'other'}]),[{publicKey:'own'}]);
row.clientVisibility.default = true;
assert.deepEqual(methods.visibleClients(row).map(c=>c.email),['Mine','Legacy']);
delete row.clientVisibility;
assert.equal(methods.visibleClients(row).length,3);
console.log('Client visibility checks passed');
