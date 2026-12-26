// Run with the two built binaries and Playwright installed. All traffic stays on loopback.
const {chromium} = require('playwright');
const {spawn} = require('node:child_process');
const {randomBytes} = require('node:crypto');
const {mkdtempSync, rmSync} = require('node:fs');
const {resolve, join} = require('node:path');
const {tmpdir} = require('node:os');
const {createServer} = require('node:http');
const {once} = require('node:events');
const assert = require('node:assert/strict');

const work = mkdtempSync(join(tmpdir(), 'nexus-browser-'));
const children = [];
const key = randomBytes(32).toString('hex');
const device = createServer((request, response) => {
    response.setHeader('content-type', 'application/json');
    if (request.method === 'POST') response.end(JSON.stringify({result: 'ok'}));
    else response.end(JSON.stringify({result: {status: {print_stats: {state: 'standby'}}}}));
});
async function listen(server) {
    server.listen(0, '127.0.0.1');
    await once(server, 'listening');
    return '127.0.0.1:' + server.address().port;
}
async function address() {
    const server = createServer();
    const host = await listen(server);
    await new Promise(done => server.close(done));
    return host;
}
async function start(file, args, host) {
    const proc = spawn(resolve(file), args, {cwd:work,env:{...process.env,NEXUS_API_KEY:key,NEXUS_LISTEN:host},stdio:'ignore'});
    children.push(proc);
    for (let i=0; i<100 && proc.exitCode===null; i++) {
        const response = await fetch('http://'+host+'/api/health').catch(()=>null);
        if (response?.status===401) return;
        await new Promise(done=>setTimeout(done,50));
    }
    throw Error('Service did not start');
}
let browser;
async function test(){
    const printer = await listen(device);
    const core = await address();
    await start(process.argv[2],[],core);
    const dashboard = await address();
    await start(process.argv[3],['-core',core,'-listen',dashboard],dashboard);
    const origin='http://'+dashboard;
    async function api(path, body, expected=200) {
        const response=await fetch(origin+'/api/'+path,{method:body?'POST':'GET',headers:{'X-Api-Key':key,'Content-Type':'application/json'},body:JSON.stringify(body)});
        assert.equal(response.status,expected,path);
        if (response.status===200) return response.json();
    }
    await api('clusters/create',{name:'Klipper',target_model:'K'});
    await api('clusters/create',{name:'Bambu',target_model:'P1S'});
    await api('clusters/toggle?id=2&enabled=false',{});
    await api('printers/add',{cluster_id:1,name:'Moon fixture',ip_address:printer,printer_type:'MOONRAKER'});
    await api('printers/add',{cluster_id:2,name:'Bambu fixture',ip_address:'127.0.0.1',serial:'fixture',printer_type:'BAMBULAB'});
    assert.deepEqual((await api('queue')).jobs,[]);
    await api('jobs/recovery');
    const upload = new FormData();
    upload.append('file', new Blob(['; printer_model = K\nG1 X1\n']), 'X1.gcode');
    const uploadResponse = await fetch(origin+'/server/files/upload',{method:'POST',headers:{'X-Api-Key':key},body:upload});
    assert.equal(uploadResponse.ok,true);
    const [job] = (await api('queue')).jobs;
    assert.equal(job.model,'K');
    assert(job.manual_only && job.review_reason);
    const assignment={job_id:job.id,cluster_id:2,printer_id:2};
    await api('jobs/assign',assignment,409);
    await api('jobs/assign',{...assignment,use_ams:true,ams_mapping:[]},409);
    await api('jobs/assign',{...assignment,use_ams:true,ams_mapping:[8]},409);
    await api('printers/control?id=1&action=g28',{},422);
    browser=await chromium.launch({channel:'chromium',headless:true});
    const page=await browser.newPage({httpCredentials:{username:'nexus',password:key},reducedMotion:'reduce'});
    page.setDefaultTimeout(6000);
    const errors=[];
    page.on('pageerror',e=>errors.push(e.message));
    await page.goto(origin);
    await page.waitForFunction(()=>document.querySelector('#ws-status').textContent==='Connected');
    if(process.env.SCREENSHOTS) await page.screenshot({path:join(process.env.SCREENSHOTS,'nexus-home.png')});
    await page.selectOption('#command-printer','1');
    assert.equal(await page.locator('#command-action option[value=g28]').count(),0);
    await page.selectOption('#command-action','pause');
    await page.focus('#command-send');
    await page.keyboard.press('Enter');
    await page.waitForFunction(()=>document.querySelector('#command-results').textContent.includes('Execution unconfirmed'));
    assert.equal((await api('commands/1')).state,'submitted');
    // A provider can finish before the POST response reaches the browser.
    const pending = {command_id:9001,printer_id:1,action:'pause',state:'accepted'};
    await page.route('**/api/printers/control*', async route=>{
        await page.evaluate(cmd=>receiveCommandResult({...cmd,state:'rejected'}),pending);
        await route.fulfill({status:202,json:pending});
    }, {times:1});
    await page.click('#command-send');
    await page.waitForFunction(()=>commands.get(9001)?.state==='rejected');
    // Miss the event during a disconnect and recover from authoritative lookup.
    const missed = {...pending,command_id:9002};
    let finished = false;
    await page.route('**/api/commands/9002',route=>route.fulfill({
        status:200,json:{...missed,state:finished?'unknown':'accepted'}
    }));
    await page.evaluate(cmd=>acceptCommand(cmd),missed);
    await page.evaluate(()=>disconnectWS());
    await page.waitForFunction(()=>document.querySelector('#ws-status').textContent==='Disconnected');
    finished = true;
    await page.evaluate(()=>connectWS());
    await page.waitForFunction(()=>commands.get(9002)?.state==='unknown');
    assert.equal(await page.evaluate(()=>commands.get(9001).state),'rejected');
    const assignments=[];
    await page.route('**/api/jobs/assign',route=>{
        assignments.push(route.request().postDataJSON());
        return route.fulfill({status:202,json:{accepted:true}});
    });
    for(const [name,value] of Object.entries({job_id:'1',cluster_id:'2',printer_id:'2'}))
        await page.fill('#assign-form [name='+name+']',value);
    for(const [width,height] of [[1440,900],[390,844]]){
        await page.setViewportSize({width,height});
        assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),'horizontal overflow '+width);
        await page.click('#assign-submit');
        await page.locator('#ams-modal').waitFor();
        assert(await page.isDisabled('#ams-confirm'));
        await page.evaluate(()=>receivePrinterStatus({printer_id:2,ams_data:{spools:[{empty:true},{slot_id:8,empty:false,material:'PLA'}]}}));
        await page.getByRole('radio',{name:/AMS slot 8/}).check();
        assert(await page.isEnabled('#ams-confirm'));
        if(process.env.SCREENSHOTS) await page.screenshot({path:join(process.env.SCREENSHOTS,'nexus-'+width+'.png')});
        await page.evaluate(()=>{ printerAmsData.get(2).received-=16000; updateMaterial(); });
        assert(await page.isDisabled('#ams-confirm'));
        await page.evaluate(()=>receivePrinterStatus({printer_id:2}));
        assert(await page.isDisabled('#ams-confirm'));
        await page.keyboard.press('Escape');
        await page.locator('#ams-modal').waitFor({state:'hidden'});
    }
    assert.equal(assignments.length,0);
    await page.click('#assign-submit');
    await page.check('#external-spool');
    await page.evaluate(()=>disconnectWS());
    await page.waitForFunction(()=>document.querySelector('#ws-status').textContent==='Disconnected');
    assert(await page.isDisabled('#ams-confirm'));
    await page.evaluate(()=>connectWS());
    await page.waitForFunction(()=>document.querySelector('#ws-status').textContent==='Connected');
    assert(await page.isDisabled('#ams-confirm'));
    await page.focus('#external-spool');
    await page.keyboard.press('Space');
    await page.click('#ams-confirm');
    await page.locator('#ams-modal').waitFor({state:'hidden'});
    await page.waitForFunction(()=>!document.querySelector('#assign-submit').disabled);
    assert.equal(assignments.length,1);
    assert.equal(assignments[0].use_ams,false);
    await page.evaluate(()=>disconnectWS());
    await page.waitForFunction(()=>document.querySelector('#ws-status').textContent==='Disconnected');
    await page.evaluate(()=>connectWS());
    await page.waitForFunction(()=>document.querySelector('#ws-status').textContent==='Connected');
    assert.deepEqual(errors,[]);
    console.log('Dashboard contract, command outcome, reconnect and material checks passed');
}
test().catch(error=>{console.error(error);process.exitCode=1}).finally(async()=>{
    await browser?.close();
    device.close();
    for(const proc of children.reverse()){
        if(proc.exitCode===null && proc.signalCode===null){const done=once(proc,'exit');proc.kill('SIGTERM');await done;}
    }
    rmSync(work,{recursive:true,force:true});
});
