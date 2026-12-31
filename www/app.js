'use strict';

const toolbar = document.getElementById('remote-toolbar');
const addRemoteSelect = document.getElementById('add-remote-select');
const remoteEmptySlot = document.getElementById('remote-empty-slot');
const progressBox = document.getElementById('sync-progress');
const progressFill = document.getElementById('sync-progress-fill');
const progressLabel = document.getElementById('sync-progress-label');
const remotePanel = document.getElementById('remote-panel');
const folderActionButton = document.getElementById('remote-folder-action');
const emptyStateBox = document.getElementById('remote-empty-state');
const emptyStateMessage = document.getElementById('remote-empty-message');
const remoteTree = document.getElementById('remote-tree');
const syncIntervalSelect = document.getElementById('sync-interval-select');
const syncModeSelect = document.getElementById('sync-mode-select');
const syncNowButton = document.getElementById('sync-now-button');
const disconnectDialog = document.getElementById('disconnect-dialog');
const disconnectDialogTitle = document.getElementById('disconnect-dialog-title');
const disconnectDialogMessage = document.getElementById('disconnect-dialog-message');

let remotes = [];
let activeRemoteName = '';
const activeTabKey = 'desktop.activeRemoteName';
let busyCount = 0;
const syncingRemotes = new Set();
const remoteStatuses = new Map();
let disconnectingRemoteName = '';
const treeCache = new Map();

const REMOTE_ICON_DOMAINS = {
	fichier: '1fichier.com',
	s3: 'aws.amazon.com',
	b2: 'backblaze.com',
	box: 'box.com',
	sharefile: 'sharefile.com',
	cloudinary: 'cloudinary.com',
	digistorage: 'digi.storage',
	dosya: 'dosya.dev',
	drime: 'drime.cloud',
	dropbox: 'dropbox.com',
	filelu: 'filelu.com',
	filen: 'filen.io',
	filescom: 'files.com',
	gofile: 'gofile.io',
	gcs: 'cloud.google.com',
	drive: 'drive.google.com',
	'google photos': 'photos.google.com',
	hidrive: 'strato.com',
	huaweidrive: 'cloud.huawei.com',
	icloud: 'icloud.com',
	imagekit: 'imagekit.io',
	internetarchive: 'archive.org',
	internxt: 'internxt.com',
	jottacloud: 'jottacloud.com',
	kdrive: 'infomaniak.com',
	koofr: 'koofr.eu',
	mailru: 'cloud.mail.ru',
	mega: 'mega.io',
	azureblob: 'azure.microsoft.com',
	azurefiles: 'azure.microsoft.com',
	onedrive: 'onedrive.live.com',
	opendrive: 'opendrive.com',
	oracleobjectstorage: 'oracle.com',
	pcloud: 'pcloud.com',
	pikpak: 'mypikpak.com',
	pixeldrain: 'pixeldrain.com',
	premiumizeme: 'premiumize.me',
	protondrive: 'proton.me',
	putio: 'put.io',
	seafile: 'seafile.com',
	storj: 'storj.io',
	sugarsync: 'sugarsync.com',
	ulozto: 'uloz.to',
	yandex: 'disk.yandex.com',
	zoho: 'zoho.com',
};

function createRemoteIcon(remoteType) {
	const fallback = document.createElement('span');
	fallback.setAttribute('aria-hidden', 'true');
	fallback.textContent = '👤';

	const domain = REMOTE_ICON_DOMAINS[String(remoteType || '').toLowerCase()];
	if (!domain) {
		return fallback;
	}

	const img = document.createElement('img');
	img.width = 18;
	img.height = 18;
	img.alt = '';
	img.referrerPolicy = 'no-referrer';
	img.src = `https://www.google.com/s2/favicons?sz=64&domain=${encodeURIComponent(domain)}`;
	img.addEventListener('error', () => {
		img.replaceWith(fallback);
	});
	return img;
}

function isBusy() {
	return busyCount > 0 || syncingRemotes.has(activeRemoteName);
}

function updateBusyUI() {
	const disabled = isBusy();
	const activeRemote = getActiveRemote();
	const canSync = Boolean(activeRemote && activeRemote.localFolder);
	addRemoteSelect.disabled = busyCount > 0;
	folderActionButton.disabled = disabled;
	folderActionButton.setAttribute('aria-disabled', activeRemote && !activeRemote.localFolder ? 'false' : (activeRemote ? 'false' : 'true'));
	syncIntervalSelect.disabled = disabled;
	syncIntervalSelect.setAttribute('aria-disabled', canSync ? 'false' : 'true');
	syncModeSelect.disabled = disabled;
	syncModeSelect.setAttribute('aria-disabled', canSync ? 'false' : 'true');
	syncNowButton.disabled = disabled;
	syncNowButton.setAttribute('aria-disabled', canSync ? 'false' : 'true');
	for (const button of toolbar.querySelectorAll('.remote-tab-button')) {
		button.setAttribute('aria-disabled', 'false');
	}
	for (const closeBtn of toolbar.querySelectorAll('.remote-tab-close')) {
		closeBtn.disabled = Boolean(disconnectingRemoteName);
	}
	for (const control of remoteTree.querySelectorAll('#sync-all-checkbox, .remote-tree-sync-btn')) {
		if (!control.classList.contains('is-inherited')) {
			control.disabled = disabled;
		}
	}
}

function requireFolderSelected() {
	const remote = getActiveRemote();
	if (!remote) {
		trigger_error('Connect a remote first.');
		return false;
	}
	if (!remote.localFolder) {
		trigger_error('Select a local sync folder first.');
		return false;
	}
	return true;
}

function beginBusy() {
	busyCount += 1;
	updateBusyUI();
}

function endBusy() {
	busyCount = Math.max(0, busyCount - 1);
	updateBusyUI();
}

function applyStatus(status, remoteName = activeRemoteName) {
	if (!status) {
		return;
	}
	if (remoteName) remoteStatuses.set(remoteName, status);
	if (remoteName !== activeRemoteName) return;
	renderStatus(status);
}

function renderStatus(status) {
	progressBox.classList.toggle('indeterminate', Boolean(status.indeterminate));
	progressBox.classList.toggle('is-error', Boolean(status.error));
	if (status.indeterminate) {
		progressFill.style.width = '';
	} else if (status.active && typeof status.percent === 'number' && status.percent > 0) {
		progressFill.style.width = `${Math.min(100, Math.max(0, status.percent))}%`;
	} else {
		progressFill.style.width = '0%';
	}
	progressLabel.textContent = status.text || 'Ready';
	progressLabel.title = status.text || '';
}

window.onRcloneStatus = (status) => {
	if (status.remoteName) {
		applyStatus(status, status.remoteName);
	} else if (!syncingRemotes.has(activeRemoteName)) {
		renderStatus(status);
	}
};
window.onRcloneSyncState = (state) => {
	if (state.syncing) {
		syncingRemotes.add(state.remoteName);
		applyStatus({ text: 'Syncing…', active: true, indeterminate: true }, state.remoteName);
	} else {
		const wasSyncing = syncingRemotes.delete(state.remoteName);
		if (wasSyncing) {
			if (activeRemoteName === state.remoteName) {
				refreshRootTreeSilently(state.remoteName);
			} else {
				clearTreeCache(state.remoteName);
			}
		}
	}
	updateBusyUI();
};

function clearTreeCache(remoteName) {
	for (const key of [...treeCache.keys()]) {
		if (key.startsWith(`${remoteName}:`)) {
			treeCache.delete(key);
		}
	}
}

function getActiveRemote() {
	return remotes.find((item) => item.name === activeRemoteName) || null;
}

function formatSize(bytes) {
	if (!bytes || bytes < 0) {
		return '';
	}
	const units = ['B', 'KB', 'MB', 'GB', 'TB'];
	let size = bytes;
	let index = 0;
	while (size >= 1024 && index < units.length - 1) {
		size /= 1024;
		index += 1;
	}
	return `${size >= 10 ? Math.round(size) : size.toFixed(1)} ${units[index]}`;
}

function remoteDisplayName(remote) {
	const number = remote.name.match(/_(\d+)$/)?.[1];
	const account = remote.email?.trim() || (Number(number) > 1 ? number : '');
	return account ? `${remote.label} (${account})` : remote.label;
}

function confirmDisconnectDialog(remote) {
	disconnectDialogTitle.textContent = `Disconnect ${remoteDisplayName(remote)}?`;
	disconnectDialogMessage.textContent =
		'All saved sync settings and folder selections for this remote will be deleted. Your local files will stay untouched.';
	return new Promise((resolve) => {
		const onClose = () => {
			disconnectDialog.removeEventListener('close', onClose);
			resolve(disconnectDialog.returnValue === 'confirm');
		};
		disconnectDialog.addEventListener('close', onClose);
		disconnectDialog.showModal();
	});
}

async function disconnectRemoteWithConfirm(remote) {
	if (!remote || disconnectingRemoteName) {
		return;
	}
	const confirmed = await confirmDisconnectDialog(remote);
	if (!confirmed) {
		return;
	}
	disconnectingRemoteName = remote.name;
	beginBusy();
	try {
		await window.rcloneDisconnect(remote.name);
		remoteStatuses.delete(remote.name);
		syncingRemotes.delete(remote.name);
		clearTreeCache(remote.name);
		remotes = remotes.filter((item) => item.name !== remote.name);
		selectRemoteTab(activeRemoteName);
	} catch (error) {
		const msg = String(error?.message || error);
		applyStatus({ text: msg, error: true }, remote.name);
		trigger_error(msg);
	} finally {
		disconnectingRemoteName = '';
		endBusy();
	}
}

function selectRemoteTab(name) {
	activeRemoteName = remotes.find(remote => remote.name === name)?.name || remotes[0]?.name || '';
	try {
		if (activeRemoteName) {
			localStorage.setItem(activeTabKey, activeRemoteName);
		} else {
			localStorage.removeItem(activeTabKey);
		}
	} catch (error) {
		console.warn(`Could not save the selected tab: ${error}`);
	}
	renderTabs();
	renderActivePanel();
}

function renderTabs() {
	for (const existing of toolbar.querySelectorAll('.remote-tab-button')) {
		existing.remove();
	}
	remoteEmptySlot.hidden = remotes.length > 0;
	for (const remote of remotes) {
		const tab = document.createElement('div');
		tab.setAttribute('role', 'button');
		tab.tabIndex = 0;
		tab.className = 'pdf-action-button remote-tab-button';
		tab.dataset.remoteName = remote.name;
		const displayName = remoteDisplayName(remote);
		tab.title = displayName;
		tab.setAttribute('aria-pressed', remote.name === activeRemoteName ? 'true' : 'false');
		tab.setAttribute('aria-disabled', 'false');

		tab.appendChild(createRemoteIcon(remote.type));
		const label = document.createElement('span');
		label.className = 'pdf-action-label';
		label.textContent = displayName;
		tab.appendChild(label);

		const closeBtn = document.createElement('button');
		closeBtn.type = 'button';
		closeBtn.className = 'remote-tab-close';
		closeBtn.title = `Disconnect ${displayName}`;
		closeBtn.setAttribute('aria-label', closeBtn.title);
		closeBtn.textContent = '×';
		closeBtn.disabled = Boolean(disconnectingRemoteName);
		closeBtn.addEventListener('click', (event) => {
			event.stopPropagation();
			disconnectRemoteWithConfirm(remote);
		});
		tab.appendChild(closeBtn);

		const activateTab = () => {
			if (busyCount > 0 || activeRemoteName === remote.name) {
				return;
			}
			selectRemoteTab(remote.name);
		};
		tab.addEventListener('click', activateTab);
		tab.addEventListener('keydown', (event) => {
			if (event.target !== tab) {
				return;
			}
			if (event.key === 'Enter' || event.key === ' ') {
				event.preventDefault();
				activateTab();
			}
		});

		toolbar.appendChild(tab);
	}
}

function getSelectedItems(remote) {
	return Array.isArray(remote?.selectedItems) ? remote.selectedItems : [];
}

function isDirectlySelected(remote, entryPath) {
	return getSelectedItems(remote).some((item) => item.path === entryPath);
}

function isCoveredByParent(remote, entryPath) {
	if (!remote) {
		return false;
	}
	if (remote.syncAll) {
		return true;
	}
	return getSelectedItems(remote).some((item) => item.isDir && entryPath.startsWith(`${item.path}/`));
}

function updateTreeSelectionUI() {
	const remote = getActiveRemote();
	if (!remote) {
		return;
	}
	const allCheckbox = document.getElementById('sync-all-checkbox');
	const countBadge = document.getElementById('remote-tree-count');
	const selected = getSelectedItems(remote);
	if (allCheckbox) {
		allCheckbox.checked = Boolean(remote.syncAll);
	}
	if (countBadge) {
		countBadge.textContent = remote.syncAll
			? 'All items'
			: selected.length === 0
				? 'None selected'
				: `${selected.length} selected`;
	}
	for (const btn of remoteTree.querySelectorAll('.remote-tree-sync-btn')) {
		const path = btn.dataset.entryPath || '';
		const inherited = isCoveredByParent(remote, path);
		const direct = !inherited && isDirectlySelected(remote, path);
		btn.classList.toggle('is-inherited', inherited);
		btn.setAttribute('aria-pressed', direct ? 'true' : 'false');
		btn.disabled = isBusy() || inherited;
		if (inherited) {
			btn.textContent = '✔️ Sync';
			btn.title = remote.syncAll ? 'Included by Sync all' : 'Included by parent folder';
		} else if (direct) {
			btn.textContent = '✔️ Sync';
			btn.title = remote.localFolder ? 'Stop syncing and delete the local copy' : 'Remove from sync';
		} else {
			btn.textContent = '➕ Sync';
			btn.title = 'Include in sync';
		}
	}
}

async function saveSelection(remote, syncAll, items) {
	beginBusy();
	try {
		const updated = await window.rcloneSetSelection(remote.name, syncAll, items);
		if (updated) {
			remote.syncAll = Boolean(updated.syncAll);
			remote.selectedItems = Array.isArray(updated.selectedItems) ? updated.selectedItems : [];
		} else {
			remote.syncAll = syncAll;
			remote.selectedItems = items;
		}
		updateTreeSelectionUI();
	} catch (error) {
		applyStatus({ text: String(error?.message || error), error: true });
		updateTreeSelectionUI();
	} finally {
		endBusy();
	}
}

const removeDialog = document.getElementById('remove-copy-dialog');
const removeCancel = document.getElementById('remove-copy-cancel');
const removeConfirm = document.getElementById('remove-copy-confirm');

removeCancel.addEventListener('click', () => removeDialog.close());
removeDialog.addEventListener('cancel', event => {
	if (removeDialog.getAttribute('aria-busy') === 'true') event.preventDefault();
});
removeDialog.addEventListener('close', () => {
	removeConfirm.onclick = null;
});

function confirmLocalRemoval(remote, entry) {
	const title = document.getElementById('remove-copy-title');
	const message = document.getElementById('remove-copy-message');
	const item = { path: entry.Path, isDir: Boolean(entry.IsDir) };
	const localFolder = remote.localFolder;
	const separator = window.desktopPlatform === 'windows' ? '\\' : '/';
	const localPath = `${localFolder.endsWith(separator) ? localFolder : localFolder + separator}${entry.Path.split('/').join(separator)}`;
	title.textContent = item.isDir ? 'Stop syncing this folder?' : 'Stop syncing this file?';
	document.getElementById('remove-copy-path').textContent = `${remoteDisplayName(remote)}\n${localPath}`;
	if (entry.LocalOnly) {
		message.textContent = item.isDir
			? 'This folder exists only on your computer and is not in the cloud yet. Deleting it will permanently remove the folder and everything in it.'
			: 'This file exists only on your computer and is not in the cloud yet. Deleting it will permanently remove it.';
	} else {
		message.textContent = item.isDir
			? 'This permanently deletes the local folder and everything in it. Unsynced files will be lost. Files already in the cloud won’t be deleted.'
			: 'This permanently deletes the local file. Unsynced changes will be lost. Any copy already in the cloud won’t be deleted.';
	}
	removeCancel.textContent = '❌ Cancel';
	removeConfirm.textContent = '🗑️ Delete and continue';
	removeConfirm.onclick = async () => {
		removeDialog.setAttribute('aria-busy', 'true');
		removeCancel.disabled = true;
		removeConfirm.disabled = true;
		title.textContent = 'Deleting local copy…';
		message.textContent = 'Please wait while the local copy is removed.';
		removeConfirm.textContent = '⏳ Please wait…';
		beginBusy();
		try {
			const updated = await window.rcloneRemoveLocalCopy(remote.name, localFolder, item);
			remote.selectedItems = updated.selectedItems || [];
			updateTreeSelectionUI();
			applyStatus({ text: 'Ready' }, remote.name);
			removeDialog.close();
			if (entry.LocalOnly) {
				if (activeRemoteName === remote.name) {
					refreshRootTreeSilently(remote.name);
				} else {
					clearTreeCache(remote.name);
				}
			}
		} catch (error) {
			const detail = String(error?.message || error);
			title.textContent = 'Could not remove local copy';
			message.textContent = detail;
			removeCancel.textContent = 'Close';
			removeConfirm.textContent = 'Retry';
			try {
				const saved = await window.rcloneGetState();
				const current = saved.find(record => record.name === remote.name);
				if (current) {
					remote.selectedItems = current.selectedItems || [];
					remote.syncAll = Boolean(current.syncAll);
					updateTreeSelectionUI();
					if (!isDirectlySelected(remote, item.path)) {
						message.textContent = `Sync is off for this item. Some local files may remain.\n\n${detail}`;
					}
				}
			} catch (refreshError) {
				message.textContent += `\n\n${refreshError?.message || refreshError}`;
			}
			applyStatus({ text: detail, error: true }, remote.name);
		} finally {
			removeDialog.removeAttribute('aria-busy');
			removeCancel.disabled = false;
			removeConfirm.disabled = false;
			endBusy();
		}
	};
	removeDialog.showModal();
}

function createTreeSyncButton(remoteName, entry) {
	const btn = document.createElement('button');
	btn.type = 'button';
	btn.className = 'remote-tree-sync-btn';
	btn.dataset.entryPath = entry.Path;
	btn.addEventListener('click', (event) => {
		event.preventDefault();
		event.stopPropagation();
		const remote = getActiveRemote();
		if (!remote || remote.name !== remoteName || isBusy() || isCoveredByParent(remote, entry.Path)) {
			return;
		}
		const current = getSelectedItems(remote);
		const exists = current.some((item) => item.path === entry.Path);
		let next;
		if (exists) {
			if (remote.localFolder) {
				confirmLocalRemoval(remote, entry);
				return;
			}
			next = current.filter((item) => item.path !== entry.Path);
		} else {
			// Drop redundant child selections when a parent folder is selected.
			const base = entry.IsDir
				? current.filter((item) => !item.path.startsWith(`${entry.Path}/`))
				: current;
			next = [...base, { path: entry.Path, isDir: Boolean(entry.IsDir) }];
		}
		saveSelection(remote, false, next);
	});
	return btn;
}

function createTreeHeader(remote) {
	const header = document.createElement('div');
	header.className = 'remote-tree-header';

	const label = document.createElement('label');
	label.className = 'remote-tree-all';
	const checkbox = document.createElement('input');
	checkbox.type = 'checkbox';
	checkbox.id = 'sync-all-checkbox';
	checkbox.checked = Boolean(remote.syncAll);
	checkbox.addEventListener('change', () => {
		const active = getActiveRemote();
		if (!active || isBusy()) {
			checkbox.checked = Boolean(active?.syncAll);
			return;
		}
		const desired = checkbox.checked;
		checkbox.checked = Boolean(active.syncAll);
		saveSelection(active, desired, getSelectedItems(active));
	});
	const text = document.createElement('span');
	text.textContent = 'Sync all';
	label.append(checkbox, text);

	const startupLabel = document.createElement('label');
	startupLabel.className = 'remote-tree-all';
	startupLabel.title = 'Sync this account when the app starts or reopens from the tray.';
	const startup = document.createElement('input');
	startup.type = 'checkbox';
	startup.defaultChecked = true;
	startup.checked = remote.syncOnStartup ?? true;
	startup.addEventListener('change', async () => {
		const enabled = startup.checked;
		startup.disabled = true;
		try {
			await window.rcloneSetSyncOnStartup(remote.name, enabled);
			remote.syncOnStartup = enabled;
		} catch (error) {
			startup.checked = remote.syncOnStartup ?? true;
			applyStatus({ text: String(error?.message || error), error: true }, remote.name);
		} finally {
			startup.disabled = false;
		}
	});
	startupLabel.append(startup, 'Sync on startup');

	const count = document.createElement('span');
	count.className = 'remote-tree-count';
	count.id = 'remote-tree-count';

	header.append(label, startupLabel, count);
	return header;
}

async function shareFolder(remote, entry, button) {
	const dialog = document.getElementById('share-dialog');
	if (dialog.open || dialog.hasAttribute('aria-busy')) {
		trigger_warning('Wait for the current link request to finish.');
		return;
	}
	const title = document.getElementById('share-title');
	const message = document.getElementById('share-message');
	const field = document.getElementById('share-url');
	const confirm = dialog.querySelector('[value="confirm"]');
	const cancel = dialog.querySelector('[value="cancel"]');
	title.textContent = 'Share folder publicly?';
	document.getElementById('share-folder').textContent = `${remoteDisplayName(remote)}: /${entry.Path}`;
	message.textContent = 'Anyone with the link may access this folder and its contents. This will create a public link or copy the existing one. The link may not expire.';
	field.hidden = true;
	field.value = '';
	confirm.hidden = false;
	cancel.textContent = 'Cancel';
	dialog.returnValue = '';
	dialog.showModal();
	await new Promise(resolve => dialog.addEventListener('close', resolve, { once: true }));
	if (dialog.returnValue !== 'confirm' || !remotes.includes(remote)) return;

	dialog.setAttribute('aria-busy', 'true');
	button.disabled = true;
	button.textContent = 'Sharing…';
	try {
		const link = await window.rclonePublicLink(remote.name, entry.Path);
		try {
			await navigator.clipboard.writeText(link);
		} catch (error) {
			title.textContent = 'Copy the public link';
			message.textContent = `The folder is public. Copy the link below. Clipboard error: ${error?.message || error}`;
			field.value = link;
			field.hidden = false;
			confirm.hidden = true;
			cancel.textContent = 'Close';
			dialog.showModal();
			field.select();
			return;
		}
		button.textContent = '✔️ Copied';
		setTimeout(() => {
			if (!button.disabled) button.textContent = '🔗 Share';
		}, 1500);
	} finally {
		dialog.removeAttribute('aria-busy');
		button.disabled = false;
		if (button.textContent === 'Sharing…') button.textContent = '🔗 Share';
	}
}

function appendFolderLinks(summary, remote, entry) {
	let url;
	if (remote.type === 'yandex' && entry.Path) {
		const path = entry.Path.split('/').map(encodeURIComponent).join('/');
		url = `https://disk.yandex.com/client/disk/${path}`;
	} else if (remote.type === 'drive' && entry.ID) {
		url = `https://drive.google.com/drive/folders/${encodeURIComponent(entry.ID)}`;
	}

	for (const copy of [false, true]) {
		if (!copy && !url) continue;
		const button = document.createElement('button');
		button.type = 'button';
		button.className = 'remote-tree-link-btn';
		button.textContent = copy ? '🔗 Share' : '🔍 Open';
		button.title = copy ? 'Share folder and copy public link' : 'Open folder in browser';
		if (copy) {
			button.hidden = true;
			remote.publicLinkSupport.then(supported => { button.hidden = !supported; });
		}
		button.setAttribute('aria-label', `${button.title}: ${entry.Name}`);
		button.addEventListener('click', async (event) => {
			event.preventDefault();
			event.stopPropagation();
			try {
				if (copy) {
					await shareFolder(remote, entry, button);
				} else {
					await window.openInDefaultBrowser(url);
				}
			} catch (error) {
				trigger_error(String(error?.message || error));
			}
		});
		summary.appendChild(button);
	}
}

function compareTreeEntries(a, b) {
	if (Boolean(a.IsDir) !== Boolean(b.IsDir)) {
		return a.IsDir ? -1 : 1;
	}
	const left = String(a.Name || '').toLowerCase();
	const right = String(b.Name || '').toLowerCase();
	return left < right ? -1 : left > right ? 1 : 0;
}

function mergeLocalEntries(remoteEntries, localEntries, parentPath = '') {
	const existing = new Set(remoteEntries.map((item) => item.Path));
	const addedEntries = [];
	for (const child of localEntries) {
		const fullPath = parentPath ? `${parentPath}/${child.Path}` : child.Path;
		if (existing.has(fullPath)) continue;
		existing.add(fullPath);
		addedEntries.push({
			...child,
			Path: fullPath,
			LocalOnly: true,
		});
	}
	if (addedEntries.length === 0) {
		return { items: remoteEntries, addedEntries };
	}
	const items = [...remoteEntries, ...addedEntries].sort(compareTreeEntries);
	return { items, addedEntries };
}

function insertEntriesIntoContainer(container, remoteName, remote, addedEntries, allItems) {
	if (!container || addedEntries.length === 0) {
		return;
	}
	const list = container.querySelector(':scope > .remote-tree-list');
	if (!list) {
		const empty = container.querySelector(':scope > .remote-tree-empty');
		const rendered = renderEntries(remoteName, allItems);
		if (empty) {
			empty.replaceWith(rendered);
		} else {
			container.appendChild(rendered);
		}
		updateTreeSelectionUI();
		return;
	}
	for (const entry of addedEntries) {
		const alreadyPresent = [...list.children].some((sibling) => sibling.dataset.entryPath === entry.Path);
		if (alreadyPresent) continue;
		const li = createEntryElement(remoteName, remote, entry);
		let inserted = false;
		for (const sibling of list.children) {
			const siblingEntry = {
				Name: sibling.dataset.entryName || '',
				IsDir: sibling.dataset.isDir === '1',
			};
			if (compareTreeEntries(entry, siblingEntry) < 0) {
				list.insertBefore(li, sibling);
				inserted = true;
				break;
			}
		}
		if (!inserted) {
			list.appendChild(li);
		}
	}
	updateTreeSelectionUI();
}

async function mergeLocalIntoTree(remote, parentPath, remoteItems, container) {
	if (!remote?.localFolder || typeof window.rcloneListLocalPath !== 'function') {
		return;
	}
	try {
		const localEntries = await window.rcloneListLocalPath(remote.name, parentPath);
		if (!remotes.includes(remote) || !Array.isArray(localEntries) || localEntries.length === 0) {
			return;
		}
		const { items, addedEntries } = mergeLocalEntries(remoteItems, localEntries, parentPath);
		if (addedEntries.length === 0) {
			return;
		}
		treeCache.set(`${remote.name}:${parentPath}`, items);
		if (activeRemoteName === remote.name && container.isConnected) {
			insertEntriesIntoContainer(container, remote.name, remote, addedEntries, items);
		}
	} catch (error) {
		const msg = String(error?.message || error);
		if (!disconnectingRemoteName && !msg.includes('context canceled')) {
			console.warn(`Could not list local folder "${parentPath}" for ${remote.name}: ${msg}`);
		}
	}
}

function createEntryElement(remoteName, remote, entry) {
	const li = document.createElement('li');
	li.dataset.entryPath = entry.Path || '';
	li.dataset.entryName = entry.Name || '';
	li.dataset.isDir = entry.IsDir ? '1' : '0';
	if (entry.IsDir) {
		const details = document.createElement('details');
		details.className = entry.LocalOnly ? 'remote-tree-folder is-local-only' : 'remote-tree-folder';

		const summary = document.createElement('summary');
		const caret = document.createElement('span');
		caret.className = 'remote-tree-caret';
		caret.textContent = '▸';
		const icon = document.createElement('span');
		icon.setAttribute('aria-hidden', 'true');
		icon.textContent = '📁';
		const name = document.createElement('span');
		name.className = 'remote-tree-name';
		name.textContent = entry.Name;
		if (entry.LocalOnly) {
			name.title = `${entry.Path} (Local only)`;
		}
		summary.append(caret, icon, name);
		if (!entry.LocalOnly) {
			appendFolderLinks(summary, remote, entry);
		}
		summary.appendChild(createTreeSyncButton(remoteName, entry));
		details.appendChild(summary);

		let loaded = false;
		details.addEventListener('toggle', async () => {
			if (!details.open || loaded || isBusy()) {
				return;
			}
			const cacheKey = `${remoteName}:${entry.Path}`;
			if (treeCache.has(cacheKey)) {
				loaded = true;
				details.appendChild(renderEntries(remoteName, treeCache.get(cacheKey)));
				updateTreeSelectionUI();
				return;
			}
			beginBusy();
			let items = [];
			try {
				if (entry.LocalOnly) {
					const localChildren = await window.rcloneListLocalPath(remoteName, entry.Path);
					items = Array.isArray(localChildren)
						? localChildren.map((child) => ({
							...child,
							Path: `${entry.Path}/${child.Path}`,
							LocalOnly: true,
						}))
						: [];
				} else {
					const children = await window.rcloneListPath(remoteName, entry.Path);
					// lsjson returns paths relative to the folder being listed.
					items = Array.isArray(children) ? children.map((child) => ({
						...child,
						Path: `${entry.Path}/${child.Path}`,
					})) : [];
				}
				treeCache.set(cacheKey, items);
				loaded = true;
				details.appendChild(renderEntries(remoteName, items));
				updateTreeSelectionUI();
			} catch (error) {
				details.open = false;
				const msg = String(error?.message || error);
				if (!disconnectingRemoteName && !msg.includes('context canceled')) {
					applyStatus({ text: msg, error: true }, remoteName);
				}
				return;
			} finally {
				endBusy();
			}
			if (!entry.LocalOnly) {
				mergeLocalIntoTree(remote, entry.Path, items, details);
			}
		});

		li.appendChild(details);
	} else {
		const row = document.createElement('div');
		row.className = entry.LocalOnly ? 'remote-tree-file is-local-only' : 'remote-tree-file';
		const icon = document.createElement('span');
		icon.setAttribute('aria-hidden', 'true');
		icon.textContent = '📄';
		const name = document.createElement('span');
		name.className = 'remote-tree-name';
		name.textContent = entry.Name;
		name.title = entry.LocalOnly ? `${entry.Path} (Local only)` : entry.Path;
		row.append(icon, name);

		const sizeText = formatSize(entry.Size);
		if (sizeText) {
			const size = document.createElement('span');
			size.className = 'remote-tree-size';
			size.textContent = sizeText;
			row.appendChild(size);
		}
		row.appendChild(createTreeSyncButton(remoteName, entry));
		li.appendChild(row);
	}
	return li;
}

function renderEntries(remoteName, entries) {
	if (!entries || entries.length === 0) {
		const empty = document.createElement('div');
		empty.className = 'remote-tree-empty';
		empty.textContent = '(empty)';
		return empty;
	}

	const list = document.createElement('ul');
	list.className = 'remote-tree-list';
	const remote = remotes.find(item => item.name === remoteName);
	if (!remote) return list;
	if (!remote.publicLinkSupport) {
		remote.publicLinkSupport = window.rcloneSupportsPublicLink(remoteName).catch(error => {
			console.error(`Public link support for ${remoteName}: ${error?.message || error}`);
			delete remote.publicLinkSupport;
			return false;
		});
	}

	for (const entry of entries) {
		list.appendChild(createEntryElement(remoteName, remote, entry));
	}

	return list;
}

function sameTreeEntries(a, b) {
	if (!Array.isArray(a) || !Array.isArray(b) || a.length !== b.length) {
		return false;
	}
	for (let i = 0; i < a.length; i += 1) {
		if (
			a[i].Path !== b[i].Path ||
			Boolean(a[i].IsDir) !== Boolean(b[i].IsDir) ||
			Boolean(a[i].LocalOnly) !== Boolean(b[i].LocalOnly) ||
			(a[i].Size || 0) !== (b[i].Size || 0)
		) {
			return false;
		}
	}
	return true;
}

async function refreshRootTreeSilently(remoteName) {
	const remote = remotes.find((item) => item.name === remoteName);
	if (!remote) return;
	const cacheKey = `${remoteName}:`;
	const previous = treeCache.get(cacheKey) || null;
	clearTreeCache(remoteName);
	try {
		const entries = await window.rcloneListPath(remoteName, '');
		if (!remotes.includes(remote)) return;
		let items = Array.isArray(entries) ? entries : [];
		if (remote.localFolder && typeof window.rcloneListLocalPath === 'function') {
			try {
				const localEntries = await window.rcloneListLocalPath(remoteName, '');
				if (!remotes.includes(remote)) return;
				if (Array.isArray(localEntries) && localEntries.length > 0) {
					items = mergeLocalEntries(items, localEntries, '').items;
				}
			} catch (localError) {
				const msg = String(localError?.message || localError);
				if (!disconnectingRemoteName && !msg.includes('context canceled')) {
					console.warn(`Could not list local folder "" for ${remoteName}: ${msg}`);
				}
			}
		}
		treeCache.set(cacheKey, items);
		if (activeRemoteName !== remoteName) return;
		if (previous && !remoteTree.hidden && sameTreeEntries(previous, items)) {
			return;
		}
		emptyStateBox.hidden = true;
		remoteTree.replaceChildren(createTreeHeader(remote), renderEntries(remoteName, items));
		remoteTree.hidden = false;
		updateTreeSelectionUI();
	} catch (error) {
		const msg = String(error?.message || error);
		if (!disconnectingRemoteName && !msg.includes('context canceled')) {
			console.warn(`Could not refresh tree for ${remoteName}: ${msg}`);
		}
	}
}

async function loadRootTree(remoteName) {
	const remote = getActiveRemote();
	const cacheKey = `${remoteName}:`;
	if (treeCache.has(cacheKey)) {
		emptyStateBox.hidden = true;
		remoteTree.replaceChildren(createTreeHeader(remote), renderEntries(remoteName, treeCache.get(cacheKey)));
		remoteTree.hidden = false;
		updateTreeSelectionUI();
		return;
	}
	remoteTree.replaceChildren();
	remoteTree.hidden = true;
	emptyStateMessage.textContent = '⏳ Loading your files...';
	emptyStateBox.hidden = false;
	try {
		const entries = await window.rcloneListPath(remoteName, '');
		if (!remotes.includes(remote)) return;
		const items = Array.isArray(entries) ? entries : [];
		treeCache.set(cacheKey, items);
		if (activeRemoteName === remoteName) {
			const current = getActiveRemote();
			emptyStateBox.hidden = true;
			remoteTree.replaceChildren(createTreeHeader(current), renderEntries(remoteName, items));
			remoteTree.hidden = false;
			updateTreeSelectionUI();
		}
		mergeLocalIntoTree(remote, '', items, remoteTree);
	} catch (error) {
		const msg = String(error?.message || error);
		if (!disconnectingRemoteName && !msg.includes('context canceled')) {
			if (!syncingRemotes.has(remoteName)) applyStatus({ text: msg, error: true }, remoteName);
			if (activeRemoteName === remoteName) {
				emptyStateMessage.textContent = msg;
				emptyStateBox.hidden = false;
			}
		}
	}
}

function setFolderButtonContent(iconText, labelText) {
	const icon = document.createElement('span');
	icon.setAttribute('aria-hidden', 'true');
	icon.textContent = iconText;
	const label = document.createElement('span');
	label.className = 'remote-folder-label';
	label.textContent = labelText;
	folderActionButton.replaceChildren(icon, label);
}

function renderActivePanel() {
	const remote = getActiveRemote();
	renderStatus(remoteStatuses.get(activeRemoteName) || { text: 'Ready' });
	if (!remote) {
		folderActionButton.classList.remove('is-connected');
		setFolderButtonContent('📁', 'Select local folder');
		folderActionButton.title = 'Connect a remote first';
		emptyStateMessage.textContent = 'Connect a remote with ➕ to choose which folders to sync.';
		emptyStateBox.hidden = false;
		remoteTree.replaceChildren();
		remoteTree.hidden = true;
		syncIntervalSelect.value = '';
		syncModeSelect.value = 'bisync';
		updateBusyUI();
		return;
	}

	syncIntervalSelect.value = remote.syncInterval || '';
	syncModeSelect.value = remote.syncMode || 'bisync';
	if (!remote.localFolder) {
		folderActionButton.classList.remove('is-connected');
		setFolderButtonContent('📁', 'Select local folder');
		folderActionButton.title = 'Select local folder';
		updateBusyUI();
		loadRootTree(remote.name);
		return;
	}

	folderActionButton.classList.add('is-connected');
	setFolderButtonContent('🔌', `Connected: ${remote.localFolder}`);
	folderActionButton.title = `Connected: ${remote.localFolder}`;
	updateBusyUI();
	loadRootTree(remote.name);
}

addRemoteSelect.addEventListener('change', async () => {
	const providerType = addRemoteSelect.value;
	const selectedOption = addRemoteSelect.options[addRemoteSelect.selectedIndex];
	const providerLabel = selectedOption ? selectedOption.textContent.trim() : providerType;
	addRemoteSelect.value = '';
	if (!providerType || busyCount > 0) {
		return;
	}

	beginBusy();
	try {
		const created = await window.rcloneConnect(providerType, providerLabel);
		if (created && created.name) {
			remotes.push(created);
			selectRemoteTab(created.name);
		}
	} catch (error) {
		const msg = String(error?.message || error);
		if (!disconnectingRemoteName && !msg.includes('context canceled')) {
			applyStatus({ text: msg, error: true });
		}
	} finally {
		endBusy();
	}
});

folderActionButton.addEventListener('click', async () => {
	if (isBusy()) {
		return;
	}
	const remote = getActiveRemote();
	if (!remote) {
		trigger_error('Connect a remote first.');
		return;
	}
	if (remote.localFolder) {
		trigger_warning(
			`To choose another local folder, click × to disconnect ${remoteDisplayName(remote)}, then reconnect it.`,
			true
		);
		return;
	}

	beginBusy();
	try {
		const updated = await window.rcloneSelectFolder(remote.name);
		if (updated && updated.localFolder) {
			remote.localFolder = updated.localFolder;
			clearTreeCache(remote.name);
			renderActivePanel();
		}
	} catch (error) {
		const msg = String(error?.message || error);
		if (!disconnectingRemoteName && !msg.includes('context canceled')) {
			applyStatus({ text: msg, error: true });
		}
	} finally {
		endBusy();
	}
});

function guardSyncSelect(selectElement) {
	selectElement.addEventListener('mousedown', (event) => {
		if (isBusy() || selectElement.getAttribute('aria-disabled') !== 'true') {
			return;
		}
		event.preventDefault();
		requireFolderSelected();
	});
	selectElement.addEventListener('keydown', (event) => {
		if (isBusy() || selectElement.getAttribute('aria-disabled') !== 'true') {
			return;
		}
		if (['Enter', ' ', 'ArrowDown', 'ArrowUp'].includes(event.key)) {
			event.preventDefault();
			requireFolderSelected();
		}
	});
}

guardSyncSelect(syncIntervalSelect);
guardSyncSelect(syncModeSelect);

syncNowButton.addEventListener('click', async () => {
	if (isBusy() || !requireFolderSelected()) {
		return;
	}
	const remote = getActiveRemote();
	if (!remote.syncAll && getSelectedItems(remote).length === 0) {
		trigger_error('Select a file or folder, or turn on Sync all.');
		return;
	}
	syncingRemotes.add(remote.name);
	updateBusyUI();
	try {
		await window.rcloneSyncNow(remote.name);
	} catch (error) {
		const msg = String(error?.message || error);
		if (disconnectingRemoteName !== remote.name && !msg.includes('context canceled')) {
			applyStatus({ text: msg, error: true }, remote.name);
			if (activeRemoteName === remote.name) trigger_error(msg);
		}
	} finally {
		syncingRemotes.delete(remote.name);
		updateBusyUI();
	}
});

syncIntervalSelect.addEventListener('change', async () => {
	const remote = getActiveRemote();
	if (!remote || isBusy()) {
		syncIntervalSelect.value = remote ? (remote.syncInterval || '') : '';
		return;
	}
	const previous = remote.syncInterval || '';
	const next = syncIntervalSelect.value;
	syncIntervalSelect.value = previous;
	beginBusy();
	try {
		const updated = await window.rcloneSetInterval(remote.name, next);
		remote.syncInterval = updated ? (updated.syncInterval || '') : next;
		syncIntervalSelect.value = remote.syncInterval;
	} catch (error) {
		syncIntervalSelect.value = previous;
		applyStatus({ text: String(error?.message || error), error: true });
	} finally {
		endBusy();
	}
});

syncModeSelect.addEventListener('change', async () => {
	const remote = getActiveRemote();
	if (!remote || isBusy()) {
		syncModeSelect.value = remote ? (remote.syncMode || 'bisync') : 'bisync';
		return;
	}
	const previous = remote.syncMode || 'bisync';
	const next = syncModeSelect.value;
	syncModeSelect.value = previous;
	beginBusy();
	try {
		const updated = await window.rcloneSetSyncMode(remote.name, next);
		remote.syncMode = updated ? (updated.syncMode || 'bisync') : next;
		syncModeSelect.value = remote.syncMode;
	} catch (error) {
		syncModeSelect.value = previous;
		applyStatus({ text: String(error?.message || error), error: true });
	} finally {
		endBusy();
	}
});

async function initialize() {
	if (typeof window.rcloneGetState !== 'function') {
		return;
	}
	try {
		const saved = await window.rcloneGetState();
		remotes = Array.isArray(saved) ? saved : [];
		let lastTab;
		try {
			lastTab = localStorage.getItem(activeTabKey);
		} catch (error) {
			console.warn(`Could not read the selected tab: ${error}`);
		}
		selectRemoteTab(lastTab);
		await window.rcloneSyncOnOpen();
	} catch (error) {
		applyStatus({ text: String(error?.message || error), error: true });
	}
}

initialize();
