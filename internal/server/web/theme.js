(function(){
"use strict";
var STORAGE_KEY="ledge_theme";
var root=document.documentElement;

function normalize(val){
return val==="light"?"light":"dark";
}

function readStored(){
try{
if(typeof window!=="undefined"&&window.localStorage){
return normalize(window.localStorage.getItem(STORAGE_KEY));
}
}catch(err){}
return "dark";
}

function writeStored(theme){
try{
if(typeof window!=="undefined"&&window.localStorage){
window.localStorage.setItem(STORAGE_KEY,theme);
}
}catch(err){}
}

function syncButtons(theme){
if(!document.querySelectorAll)return;
var isLight=theme==="light";
var title=isLight?"Switch to dark theme":"Switch to light theme";
var btns=document.querySelectorAll("[data-theme-toggle]");
for(var i=0;i<btns.length;i++){
btns[i].setAttribute("aria-pressed",isLight?"true":"false");
btns[i].setAttribute("title",title);
}
}

function applyTheme(theme){
var next=normalize(theme);
if(root&&root.setAttribute){
root.setAttribute("data-theme",next);
}
syncButtons(next);
return next;
}

function findToggle(el){
while(el&&el!==document){
if(el.getAttribute&&el.getAttribute("data-theme-toggle")!==null){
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
syncButtons(current);
});
}
document.addEventListener("click",function(e){
var btn=findToggle(e&&e.target);
if(!btn)return;
current=applyTheme(current==="light"?"dark":"light");
writeStored(current);
});
}

if(typeof window!=="undefined"&&window.addEventListener){
window.addEventListener("storage",function(e){
if(!e||e.key!==STORAGE_KEY)return;
current=applyTheme(e.newValue);
});
}
})();
