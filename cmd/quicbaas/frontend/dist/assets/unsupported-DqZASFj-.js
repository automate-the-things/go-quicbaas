import{T as o}from"./index-CUS-Aryt.js";function s(t,e,n){return new Proxy({},{get(u,r){if(!(typeof r!="string"||r==="then"))return async()=>{throw new o(t,e,n,r)}}})}export{s as u};
