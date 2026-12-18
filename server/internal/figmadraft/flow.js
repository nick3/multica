async function createFlow({page, node, file, title, marker, layout}) {
  const p = await figma.getNodeByIdAsync(page);
  if (p?.type !== "PAGE") throw Error("Invalid page");
  await figma.setCurrentPageAsync(p);
  const source = await figma.getNodeByIdAsync(node);
  const onPage = () => source && !source.removed && ["COMPONENT_SET","FRAME"].includes(source.type) &&
    (source.parent?.id === page || (source.parent?.type === "SECTION" && source.parent.parent?.id === page));
  if (!onPage()) throw Error("Check source and page");
  const {width:w,height:h,columns=3,background="ffffff",common=[],screens} = layout;
  function requireValue(ok, field) { if (!ok) throw Error("Check flow "+field); }
  const size = x => Number.isInteger(x) && x > 0 && x <= 4096;
  requireValue(size(w) && size(h) && size(columns) && columns<=16, "dimensions");
  requireValue(Array.isArray(screens) && screens.length>=1 && screens.length<=16 && Array.isArray(common),"screens");
  const colors = hex => {
    requireValue(typeof hex === "string" && /^#?[0-9a-f]{6}$/i.test(hex),"color");
    const n = parseInt(hex.replace("#",""),16);
    return [{type:"SOLID",color:{r:(n>>16)/255,g:((n>>8)&255)/255,b:(n&255)/255}}];
  };
  const bg = colors(background);
  const fonts = new Map();
  let count=0;
  for (const s of screens) {
    requireValue(typeof s.name==="string" && s.name.trim() && Array.isArray(s.layers) && s.layers.length, "screen");
    count+=common.length+s.layers.length;
    requireValue(count<=1600,"layer count");
    for (const layer of [...common,...s.layers]) {
      requireValue(Array.isArray(layer),"layer format");
      const [kind,x,y,a,b,c,v,content,style="Regular",align="LEFT"] = layer;
      requireValue(["rect","ellipse","text"].includes(kind) && [x,y,a,b].every(Number.isFinite) &&
        x>=0 && y>=0 && a>0 && b>0 && x+a<=w && y+b<=h,"bounds in "+s.name);
      colors(c);
      if (kind==="text") {
        requireValue(size(v) && v<=256 && typeof content==="string" && ["Regular","Medium","Bold"].includes(style) &&
          ["LEFT","CENTER","RIGHT"].includes(align),"text in "+s.name);
        fonts.set(style,{family:"Noto Sans SC",style});
      } else if (kind==="rect") {
        if (v!=null) requireValue(Number.isFinite(v) && v>=0,"radius");
        if (content) colors(content);
      }
    }
  }
  const result = (root,reused) => ({id:root.id,page,reused,url:"https://www.figma.com/design/"+file+"?node-id="+root.id.replace(":","-"),
    screens:root.children.map(n=>({id:n.id,name:n.name}))});
  for (const font of fonts.values()) await figma.loadFontAsync(font);
  if (!onPage() || figma.currentPage.id!==page) throw Error("Page changed");
  const old=p.children;
  const previous=old.filter(n=>n.name.endsWith(marker));
  if (previous.length) {
    const f=previous[0];
    requireValue(previous.length===1 && f.type==="FRAME" && f.name===title+" · "+marker &&
      f.children.length===screens.length && f.children.every((n,i)=>n.name===screens[i].name),"existing draft");
    return result(f,true);
  }
  const right=old.reduce((edge,n)=>{
    const a=n.absoluteBoundingBox || n, b=n.absoluteRenderBounds || a;
    return Math.max(edge,a.x+a.width,b.x+b.width);
  },0);
  requireValue(Number.isFinite(right),"page bounds");
  const cols=Math.min(columns,screens.length),rows=Math.ceil(screens.length/cols);
  const root=figma.createFrame();
  try {
    root.name="[pending] "+marker;
    root.resize(40+cols*(w+40),40+rows*(h+40));
    root.x=Math.ceil(right)+160;
    root.y=Math.round(source.absoluteBoundingBox?.y ?? source.y);
    root.fills=colors("ecf2f7");
    for (const [i,s] of screens.entries()) {
      const frame=figma.createFrame();
      root.appendChild(frame);
      frame.name=s.name;
      frame.resize(w,h);
      frame.x=40+(i%cols)*(w+40);
      frame.y=40+Math.floor(i/cols)*(h+40);
      frame.fills=bg;
      for (const [kind,x,y,a,b,c,v,content,style="Regular",align="LEFT"] of [...common,...s.layers]) {
        const n=kind==="text"?figma.createText():kind==="rect"?figma.createRectangle():figma.createEllipse();
        frame.appendChild(n);
        if (kind==="text") {
          n.fontName=fonts.get(style);
          n.fontSize=v;
          n.characters=content;
          n.textAutoResize="NONE";
          n.textAlignHorizontal=align;
          n.textAlignVertical="CENTER";
        } else if (kind==="rect") {
          n.cornerRadius=v ?? 0;
          if (content) { n.strokes=colors(content); n.strokeAlign="INSIDE"; }
        }
        n.resize(a,b);
        n.x=x;
        n.y=y;
        n.fills=colors(c);
      }
    }
    requireValue(root.parent?.id===page && root.x>right && onPage(),"placement");
    root.name=title+" · "+marker;
    return result(root,false);
  } catch (e) {
    root.remove();
    throw e;
  }
}
