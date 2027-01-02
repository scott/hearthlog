(function(){
"use strict";
var STORAGE_KEY="ledge_theme";
var root=document.documentElement;

var THEMES=Object.create(null);
THEMES["dark"]={label:"Dark",scheme:"dark"};
THEMES["light"]={label:"Light",scheme:"light"};
THEMES["system"]={label:"System",scheme:"system"};
THEMES["claude"]={label:"Claude Warm",scheme:"dark"};
THEMES["cursor"]={label:"Cursor Dark",scheme:"dark"};
THEMES["tokyo-night"]={label:"Tokyo Night",scheme:"dark"};
THEMES["catppuccin-mocha"]={label:"Catppuccin Mocha",scheme:"dark"};
THEMES["gruvbox-dark"]={label:"Gruvbox Dark",scheme:"dark"};
THEMES["dracula"]={label:"Dracula",scheme:"dark"};
THEMES["nord"]={label:"Nord",scheme:"dark"};
THEMES["github-light"]={label:"GitHub Light",scheme:"light"};
THEMES["catppuccin-latte"]={label:"Catppuccin Latte",scheme:"light"};
THEMES["solarized-light"]={label:"Solarized Light",scheme:"light"};

var lightMedia=null;
try{
if(typeof window!=="undefined"&&typeof window.matchMedia==="function"){
lightMedia=window.matchMedia("(prefers-color-scheme: light)");
}
}catch(err){}

function systemScheme(){
return lightMedia&&lightMedia.matches?"light":"dark";
}

function normalize(val){
if(typeof val==="string"&&THEMES[val])return val;
return "dark";
}

function readStored(){
try{
if(typeof window!=="undefined"&&window.localStorage){
return normalize(window.localStorage.getItem(STORAGE_KEY));
}
}catch(err){}
return "dark";
}

function writeStored(pref){
try{
if(typeof window!=="undefined"&&window.localStorage){
window.localStorage.setItem(STORAGE_KEY,pref);
}
}catch(err){}
}

function resolve(pref){
var p=normalize(pref);
var meta=THEMES[p];
var scheme=meta.scheme==="system"?systemScheme():meta.scheme;
var theme=p==="system"?scheme:p;
return {pref:p,theme:theme,scheme:scheme,label:meta.label};
}

function setClass(el,name,on){
if(el&&el.classList&&typeof el.classList.toggle==="function"){
el.classList.toggle(name,!!on);
}
}

function syncControls(state){
if(!document.querySelectorAll)return;
var isLight=state.scheme==="light";
var title=isLight?"Switch to dark theme":"Switch to light theme";
var toggles=document.querySelectorAll("[data-theme-toggle]");
for(var i=0;i<toggles.length;i++){
toggles[i].setAttribute("aria-pressed",isLight?"true":"false");
toggles[i].setAttribute("title",title);
}
var selectors=document.querySelectorAll("[data-theme-select]");
for(var j=0;j<selectors.length;j++){
var val=selectors[j].getAttribute("data-theme-select");
var active=val===state.pref;
selectors[j].setAttribute("aria-pressed",active?"true":"false");
setClass(selectors[j],"theme-option-active",active);
}
var activeLabels=document.querySelectorAll("[data-theme-active-label]");
var labelText=state.pref==="system"?"System ("+(isLight?"Light":"Dark")+")":state.label;
for(var k=0;k<activeLabels.length;k++){
activeLabels[k].textContent=labelText;
}
var sysText=systemScheme()==="light"?"OS: Light":"OS: Dark";
var sysLabels=document.querySelectorAll("[data-theme-system-label]");
for(var m=0;m<sysLabels.length;m++){
sysLabels[m].textContent=sysText;
}
}

function applyTheme(pref){
var state=resolve(pref);
if(root&&root.setAttribute){
root.setAttribute("data-theme",state.theme);
root.setAttribute("data-color-scheme",state.scheme);
root.setAttribute("data-theme-pref",state.pref);
}
syncControls(state);
return state;
}

function findAttr(el,attr){
while(el&&el!==document){
if(el.getAttribute&&el.getAttribute(attr)!==null){
return el;
}
el=el.parentNode;
}
return null;
}

var current=applyTheme(readStored());

if(document.addEventListener){
if(document.readyState==="loading"){
document.addEventListener("DOMContentLoaded",function(){
syncControls(current);
});
}
document.addEventListener("click",function(e){
var target=e&&e.target;
var selBtn=findAttr(target,"data-theme-select");
if(selBtn){
current=applyTheme(selBtn.getAttribute("data-theme-select"));
writeStored(current.pref);
return;
}
var toggleBtn=findAttr(target,"data-theme-toggle");
if(toggleBtn){
current=applyTheme(current.scheme==="light"?"dark":"light");
writeStored(current.pref);
}
});
}

if(lightMedia){
var onMediaChange=function(){
if(current.pref==="system"){
current=applyTheme("system");
}else{
syncControls(current);
}
};
if(typeof lightMedia.addEventListener==="function"){
lightMedia.addEventListener("change",onMediaChange);
}else if(typeof lightMedia.addListener==="function"){
lightMedia.addListener(onMediaChange);
}
}

if(typeof window!=="undefined"&&window.addEventListener){
window.addEventListener("storage",function(e){
if(!e)return;
if(e.key===null){
current=applyTheme(readStored());
return;
}
if(e.key!==STORAGE_KEY)return;
current=applyTheme(e.newValue);
});
}
})();
