import { act, fireEvent, render, screen, waitFor, cleanup } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import ClipFeedBanner from '../src/components/ClipFeedBanner'
const mocks=vi.hoisted(()=>({getClipFeedSuggestion:vi.fn(),addFeed:vi.fn()}))
vi.mock('../src/api/client',()=>mocks)
const suggestion={url:'https://blog.example/feed',title:'作者的博客',scope:'blog.example'}
beforeEach(()=>{vi.clearAllMocks();sessionStorage.clear();localStorage.setItem('user',JSON.stringify({id:1}));localStorage.setItem('token','test');mocks.getClipFeedSuggestion.mockResolvedValue({suggestion});mocks.addFeed.mockResolvedValue({id:5})})
afterEach(cleanup)
it('offers a verified source and subscribes once without navigation',async()=>{
 render(<ClipFeedBanner articleId={1}/>);
 fireEvent.click(await screen.findByRole('button',{name:'一键订阅'}));
 await waitFor(()=>expect(mocks.addFeed).toHaveBeenCalledWith(suggestion.url,'rss',false,suggestion.title))
 await waitFor(()=>expect(screen.queryByRole('region',{name:'发现可订阅来源'})).toBeNull())
})
it('silently hides missing results and discovery errors',async()=>{
 mocks.getClipFeedSuggestion.mockResolvedValue({suggestion:null});const view=render(<ClipFeedBanner articleId={1}/>);
 await waitFor(()=>expect(mocks.getClipFeedSuggestion).toHaveBeenCalled());expect(screen.queryByRole('region')).toBeNull();view.unmount()
 mocks.getClipFeedSuggestion.mockRejectedValue(new Error('offline'));render(<ClipFeedBanner articleId={2}/>);
 await act(async()=>{});expect(screen.queryByRole('region')).toBeNull()
})
it('dismisses for this account and article for the session',async()=>{
 const view=render(<ClipFeedBanner articleId={1}/>);fireEvent.click(await screen.findByRole('button',{name:'关闭订阅提醒'}));view.unmount()
 render(<ClipFeedBanner articleId={1}/>);await act(async()=>{});expect(screen.queryByRole('region')).toBeNull();expect(mocks.getClipFeedSuggestion).toHaveBeenCalledTimes(1)
})
it('discards a late result when switching articles',async()=>{
 let resolve!:(result:{suggestion:typeof suggestion})=>void
 mocks.getClipFeedSuggestion.mockReturnValueOnce(new Promise(r=>{resolve=r})).mockResolvedValueOnce({suggestion:null})
 const view=render(<ClipFeedBanner articleId={1}/>);view.rerender(<ClipFeedBanner articleId={2}/>);
 await act(async()=>{resolve({suggestion})});expect(screen.queryByRole('region')).toBeNull()
})
it('keeps failed subscriptions retryable and treats duplicate as subscribed',async()=>{
 mocks.addFeed.mockRejectedValueOnce(new Error('offline')).mockRejectedValueOnce({response:{status:409}})
 render(<ClipFeedBanner articleId={1}/>);fireEvent.click(await screen.findByRole('button',{name:'一键订阅'}));
 expect((await screen.findByRole('alert')).textContent).toContain('订阅失败')
 fireEvent.click(screen.getByRole('button',{name:'一键订阅'}));await waitFor(()=>expect(screen.queryByRole('region')).toBeNull())
})
