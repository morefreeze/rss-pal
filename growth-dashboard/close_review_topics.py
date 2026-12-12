"""Run on the Mac host. Use a dedicated background Feishu Web tab as group owner."""
import json
import re
import subprocess
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1] / ".orca-workflow"
SESSION = "rss-pal-close-reviews"


def browser(*args):
    result = subprocess.run(["opencli", "browser", SESSION, *args], capture_output=True,
                            text=True, timeout=20, check=True)
    return result.stdout.strip()


def evaluate(js):
    return browser("eval", "(()=>{" + js + "})()")


def wait(js, timeout=12):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        result = evaluate(js)
        if result in ("ok", "closed"):
            return result
        if result != "wait":
            raise RuntimeError("unexpected page")
        time.sleep(0.4)
    raise TimeoutError("Feishu Web UI unavailable")


GROUP = """
const group = 'rss pal待review';
const here = () => ['https://www.feishu.cn','https://bytedance.larkoffice.com'].includes(location.origin) &&
    document.querySelector('.groupWindow_groupName')?.innerText.trim() === group;
"""
ENTER = GROUP + """
if(here()) return 'ok';
const matches = [...document.querySelectorAll('div')].filter(e=>e.innerText===group && !e.children.length);
if(matches.length===1) matches[0].click();
return 'wait';
"""
TARGET = GROUP + r"""
if(!here()) return 'stop';
const matches = [...document.querySelectorAll('.threadMsg')].filter(p=>{
    const header = p.querySelector('.universal-card-header')?.innerText || '';
    return p.innerText.split('\n')[0].trim()==='rss-pal-warning' &&
           header.includes('· '+label) && p.innerText.includes('审核编号 · '+code);
});
if(matches.length>1) return 'stop';
if(!matches.length){
    const list = document.querySelector('.threadMsg')?.closest('.scroller');
    if(seek && list){
        if(!list.dataset.reviewSearch){
            list.dataset.reviewSearch='1';
            list.scrollTop=list.scrollHeight;
        }else{
            list.scrollTop=Math.max(0,list.scrollTop-list.clientHeight*0.9);
        }
    }
    return 'wait';
}
const target = matches[0];
"""
MENU = """
if(document.querySelector('.ud__confirm,.MessageContextMenuContainer')) return 'stop';
const header = target.querySelector('.universal-card-text');
header.scrollIntoView({block:'center'});
const rect = header.getBoundingClientRect();
header.dispatchEvent(new MouseEvent('contextmenu',{view:window,bubbles:true,cancelable:true,
    button:2,buttons:2,clientX:rect.left+8,clientY:rect.top+8}));
return 'ok';
"""
SELECT = """
const menus = document.querySelectorAll('.MessageContextMenuContainer');
if(!menus.length) return 'wait';
if(menus.length!==1) return 'stop';
const entries = [...menus[0].querySelectorAll('*')].reverse();
if(entries.some(e=>e.innerText?.trim()==='重新打开话题')) return 'closed';
const close = entries.find(e=>e.innerText?.trim()==='关闭话题');
if(!close) return 'stop';
if(verify) return "stop";
close.click();
return 'ok';
"""
CONFIRM = """
const dialogs = document.querySelectorAll('.ud__confirm');
if(!dialogs.length) return 'wait';
if(dialogs.length!==1 || !dialogs[0].innerText.includes('关闭话题后，此话题将无法添加新的回复')) return 'stop';
const buttons = [...dialogs[0].querySelectorAll('button')].filter(b=>b.innerText.trim()==='关闭');
if(buttons.length!==1) return 'stop';
buttons[0].click();
return 'ok';
"""


def close(version, status):
    label = {"approved": "已通过", "rejected": "已驳回"}[status]
    if not re.fullmatch("[a-f0-9]{64}", version):
        raise ValueError("invalid version")
    prefix = f"const code='{version[:20]}',label='{label}';" + TARGET
    try:
        browser("open", "https://www.feishu.cn/messenger/", "--window", "background")
        wait(ENTER, 25)
        wait("const seek=true;" + prefix + MENU, 28)
        prefix = "const seek=false;" + prefix
        if wait("const verify=false;" + prefix + SELECT) == "closed":
            return
        wait(prefix + CONFIRM)
        time.sleep(1)
        wait(prefix + MENU)
        if wait("const verify=true;" + prefix + SELECT) != "closed":
            raise RuntimeError("closure not confirmed")
    finally:
        browser("close")


def main():
    state_path = ROOT / "feishu-review-state.json"
    closed = ROOT / "feishu-closed-topics"
    if not state_path.exists():
        return
    for topic in json.loads(state_path.read_text())["topics"].values():
        status = topic.get("resolved")
        if status not in ("approved", "rejected") or not topic.get("message"):
            continue
        version = topic["version"]
        marker = closed / version
        if marker.exists():
            continue
        try:
            close(version, status)
            closed.mkdir(exist_ok=True)
            marker.touch()
            print("Confirmed closed", version[:8], flush=True)
        except Exception as exc:
            print("Close deferred", version[:8], type(exc).__name__, flush=True)


if __name__ == "__main__":
    main()
